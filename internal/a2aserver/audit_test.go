package a2aserver_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/a2aserver"
	"doot/internal/agent"
	"doot/internal/store"
)

func ev(names ...string) []string { return names }

func TestAutoAnswerIsAuditedEndToEnd(t *testing.T) {
	r := newExRig(t, modes)
	task := r.ask(t, r.client(t, knownToken), "status", "How is the project?")
	id := string(task.ID)

	if got := r.audit.eventsFor(id); !reflect.DeepEqual(got, ev("received", "mode_decided", "drafted", "delivered")) {
		t.Fatalf("events = %v", got)
	}
	req, ok := r.audit.request(id)
	if !ok {
		t.Fatal("request was not recorded")
	}
	if req.CallerID != knownID || req.Topic != "status" || req.Question != "How is the project?" ||
		req.Mode != "auto" || req.State != store.StateCompleted ||
		req.DraftText != draftText || len(req.DraftSources) != 1 || req.DraftSources[0].Path != "a.md" ||
		!strings.Contains(req.FinalText, draftText) {
		t.Fatalf("request = %+v", req)
	}
	if r.audit.count() != 1 {
		t.Fatalf("requests recorded = %d", r.audit.count())
	}
}

func TestRefusalsAreAudited(t *testing.T) {
	for name, tc := range map[string]struct {
		skill any
		q     string
		topic string
	}{
		"never mode":     {"salaries", "What do people earn?", "salaries"},
		"unknown topic":  {"ghost", "hello", "ghost"},
		"no skill":       {nil, "hello", ""},
		"blank question": {"status", "   ", "status"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newExRig(t, modes)
			task := r.ask(t, r.client(t, knownToken), tc.skill, tc.q)
			id := string(task.ID)
			if got := r.audit.eventsFor(id); !reflect.DeepEqual(got, ev("received", "mode_decided", "delivered")) {
				t.Fatalf("events = %v", got)
			}
			req, _ := r.audit.request(id)
			if req.State != store.StateRejected || req.Mode != "never" || req.Topic != tc.topic || req.CallerID != knownID {
				t.Fatalf("request = %+v", req)
			}
			if r.ag.count() != 0 {
				t.Fatal("model called")
			}
		})
	}
}

func TestGateFailureIsAuditedAsARefusal(t *testing.T) {
	r := newExRig(t, modes)
	r.gate.err = errBoom
	task := r.ask(t, r.client(t, knownToken), "status", "q")
	d := r.audit.detailsFor(string(task.ID))
	if len(d) != 3 || d[1].Event != "mode_decided" || !strings.Contains(d[1].Detail, "policy_error") {
		t.Fatalf("events = %+v", d)
	}
}

func TestAskPathIsAuditedUntilDelivery(t *testing.T) {
	r := newExRig(t, modes)
	cl := r.client(t, knownToken)
	task := r.ask(t, cl, "decisions", "Why Go?")
	id := string(task.ID)
	if got := r.audit.eventsFor(id); !reflect.DeepEqual(got, ev("received", "mode_decided", "drafted", "queued")) {
		t.Fatalf("events = %v", got)
	}
	if req, _ := r.audit.request(id); req.State != store.StateInputRequired || req.Mode != "ask" {
		t.Fatalf("request = %+v", req)
	}

	// Polling while the owner has not decided writes nothing.
	for i := 0; i < 3; i++ {
		if _, err := follow(cl, task); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.audit.eventsFor(id); len(got) != 4 {
		t.Fatalf("polling wrote audit rows: %v", got)
	}

	_ = r.ap.Resolve(task.ID, true, "Owner's answer")
	done, err := follow(cl, task)
	if err != nil || done.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("follow-up: %v %v", done, err)
	}
	got := r.audit.eventsFor(id)
	if !reflect.DeepEqual(got, ev("received", "mode_decided", "drafted", "queued", "delivered")) {
		t.Fatalf("events = %v", got)
	}
	if d := r.audit.detailsFor(id); !strings.Contains(d[4].Detail, "completed") {
		t.Fatalf("delivered detail = %q", d[4].Detail)
	}
}

func TestRejectedAskIsDeliveredAsRejected(t *testing.T) {
	r := newExRig(t, modes)
	cl := r.client(t, knownToken)
	task := r.ask(t, cl, "decisions", "q")
	_ = r.ap.Resolve(task.ID, false, "")
	if _, err := follow(cl, task); err != nil {
		t.Fatal(err)
	}
	d := r.audit.detailsFor(string(task.ID))
	if last := d[len(d)-1]; last.Event != "delivered" || !strings.Contains(last.Detail, "rejected") {
		t.Fatalf("last = %+v", last)
	}
}

func TestFailureIsAuditedWithoutErrorText(t *testing.T) {
	r := newExRig(t, modes)
	r.ag.err = errBoomSecret
	task := r.ask(t, r.client(t, knownToken), "status", "q")
	id := string(task.ID)
	if got := r.audit.eventsFor(id); !reflect.DeepEqual(got, ev("received", "mode_decided", "failed")) {
		t.Fatalf("events = %v", got)
	}
	if req, _ := r.audit.request(id); req.State != store.StateFailed {
		t.Fatalf("state = %s", req.State)
	}
	for _, d := range r.audit.detailsFor(id) {
		if strings.Contains(d.Detail, "SECRETDETAIL") || strings.Contains(d.Detail, "sk-ant") {
			t.Fatalf("audit detail leaks the error: %q", d.Detail)
		}
	}
}

// Details are small and structured; the question and the reply live in the request row.
func TestAuditDetailsHoldNoQuestionOrAnswerText(t *testing.T) {
	r := newExRig(t, modes)
	task := r.ask(t, r.client(t, knownToken), "status", "A very specific question about launch dates")
	for _, d := range r.audit.detailsFor(string(task.ID)) {
		if strings.Contains(d.Detail, "launch dates") || strings.Contains(d.Detail, draftText) {
			t.Fatalf("detail holds content: %+v", d)
		}
		if len(d.Detail) > 600 {
			t.Fatalf("detail is %d bytes", len(d.Detail))
		}
	}
	var drafted string
	for _, d := range r.audit.detailsFor(string(task.ID)) {
		if d.Event == "drafted" {
			drafted = d.Detail
		}
	}
	if !strings.Contains(drafted, "a.md") || !strings.Contains(drafted, `"grounded":true`) {
		t.Fatalf("drafted detail = %q", drafted)
	}
}

// If the trail cannot be written, nothing is answered: no model call, no reply.
func TestAuditFailureFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		failing  string
		topic    string
		wantCall int // model calls allowed
	}{
		{"record", "status", 0},
		{"mode_decided", "status", 0},
		{"drafted", "status", 1},
		{"delivered", "status", 1},
		{"queued", "decisions", 1},
	} {
		t.Run(tc.failing+"/"+tc.topic, func(t *testing.T) {
			r := newExRig(t, modes)
			r.audit.fail(tc.failing)
			task := r.ask(t, r.client(t, knownToken), tc.topic, "q")
			if task.Status.State != a2a.TaskStateFailed {
				t.Fatalf("state = %s, want failed", task.Status.State)
			}
			if strings.Contains(taskJSON(t, task), draftText) {
				t.Fatal("an unaudited answer reached the asker")
			}
			if r.ag.count() != tc.wantCall {
				t.Fatalf("model calls = %d, want %d", r.ag.count(), tc.wantCall)
			}
			if len(r.ap.Pending()) != 0 {
				t.Fatal("an unaudited draft was queued")
			}
		})
	}
}

// Collecting an approved answer whose delivery cannot be recorded leaves the task retryable.
func TestDeliveryAuditFailureOnFollowUpIsRetryable(t *testing.T) {
	r := newExRig(t, modes)
	cl := r.client(t, knownToken)
	task := r.ask(t, cl, "decisions", "q")
	_ = r.ap.Resolve(task.ID, true, "Owner's answer")
	r.audit.fail("delivered")
	got, err := follow(cl, task)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.State != a2a.TaskStateInputRequired || strings.Contains(taskJSON(t, got), "Owner's answer") {
		t.Fatalf("state=%s json=%s", got.Status.State, taskJSON(t, got))
	}
	r.audit.mu.Lock()
	delete(r.audit.failOn, "delivered")
	r.audit.mu.Unlock()
	got, err = follow(cl, task)
	if err != nil || got.Status.State != a2a.TaskStateCompleted || !strings.Contains(taskText(got), "Owner's answer") {
		t.Fatalf("retry: %v %v", got, err)
	}
}

func TestNewRequiresAnAuditLogWithTheExecutor(t *testing.T) {
	o := testOptions("https://h.example.com", newFakeCallers())
	o.Gate, o.Answerer, o.Approvals, o.Audit = &fakeGate{}, &fakeAgent{ans: agent.Answer{}}, newMemApprovals(1), nil
	if _, err := a2aserver.New(o); err == nil {
		t.Fatal("New accepted a real executor with no audit log")
	}
}

var errBoomSecret = constErr("SECRETDETAIL: api key sk-ant-xyz at /Users/me/notes")
