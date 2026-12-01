package a2aserver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/agent"
	"doot/internal/store"
)

// Fake secrets, built by concatenation so no scanner mistakes them for leaks.
var (
	leakAWS  = "AKIA" + "IOSFODNN7EXAMPLE"
	leakJWT  = "eyJhbGciOiJIUzI1NiJ9" + ".eyJzdWIiOiIxMjM0NTY3ODkwIn0" + ".dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	leakCard = "4111 1111 1111 1111"
	leakGH   = "ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789"
	leakPEM  = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEF\n-----END PRIVATE KEY-----"
	leaks    = []string{leakAWS, leakJWT, leakCard, leakGH, "MIIEvQIBADANBgkqhkiG9w0BAQEF"}
)

func secretText() string {
	return "Deploy with " + leakAWS + ", session " + leakJWT + ", card " + leakCard + ".\n" + leakPEM
}

// assertClean checks the asker sees placeholders and none of the secrets, in
// the text or anywhere in the task (metadata included), and that the audit
// trail records rule names and counts but never the matched text.
func assertClean(t *testing.T, r *exRig, task *a2a.Task, wantRules ...string) {
	t.Helper()
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state = %s, want completed", task.Status.State)
	}
	js := taskJSON(t, task)
	for _, s := range leaks {
		if strings.Contains(js, s) {
			t.Fatalf("secret %q reached the asker: %s", s, js)
		}
	}
	text := taskText(task)
	for _, rule := range wantRules {
		if !strings.Contains(text, "[redacted:"+rule+"]") && !strings.Contains(js, "[redacted:"+rule+"]") {
			t.Fatalf("no [redacted:%s] in %s", rule, js)
		}
	}
	id := string(task.ID)
	req, _ := r.audit.request(id)
	for _, s := range leaks {
		if strings.Contains(req.FinalText, s) {
			t.Fatalf("secret stored as delivered: %q", req.FinalText)
		}
	}
	var delivered string
	for _, e := range r.audit.detailsFor(id) {
		for _, s := range leaks {
			if strings.Contains(e.Detail, s) {
				t.Fatalf("audit %s detail holds matched text: %q", e.Event, e.Detail)
			}
		}
		if e.Event == store.EventDelivered {
			delivered = e.Detail
		}
	}
	for _, rule := range wantRules {
		if !strings.Contains(delivered, `"`+rule+`":`) {
			t.Fatalf("delivered detail %q lacks rule %s", delivered, rule)
		}
	}
}

func TestAutoAnswerIsRedacted(t *testing.T) {
	r := newExRig(t, modes)
	r.ag.ans.Text = secretText()
	task := r.ask(t, r.client(t, knownToken), "status", "How do I deploy?")
	assertClean(t, r, task, "aws_key", "jwt", "card_number", "private_key")
	if d := r.audit.detailsFor(string(task.ID)); !strings.Contains(d[len(d)-1].Detail, `"aws_key":1`) {
		t.Fatalf("delivered detail = %q", d[len(d)-1].Detail)
	}
}

func TestArtifactMetadataIsRedacted(t *testing.T) {
	r := newExRig(t, modes)
	r.ag.ans = agent.Answer{
		Text:    "See the note.",
		Sources: []agent.Source{{Path: "keys/" + leakGH + ".md", UpdatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)}},
	}
	task := r.ask(t, r.client(t, knownToken), "status", "Which note?")
	assertClean(t, r, task, "github_token")
	meta := task.Artifacts[0].Metadata["label"].(map[string]any)
	src := meta["sources"].([]any)[0].(map[string]any)
	if src["path"] != "keys/[redacted:github_token].md" {
		t.Fatalf("metadata path = %v", src["path"])
	}
	if !strings.Contains(taskText(task), "keys/[redacted:github_token].md") {
		t.Fatalf("label text not redacted: %q", taskText(task))
	}
}

func TestLookalikesReachTheAskerUnchanged(t *testing.T) {
	r := newExRig(t, modes)
	plain := "Order #2024-0001-5523, ticket 550e8400-e29b-41d4-a716-446655440000, ref 4111 1111 1111 1112."
	r.ag.ans.Text = plain
	task := r.ask(t, r.client(t, knownToken), "status", "Order?")
	if !strings.Contains(taskText(task), plain) {
		t.Fatalf("lookalikes changed: %q", taskText(task))
	}
	if d := r.audit.detailsFor(string(task.ID)); strings.Contains(d[len(d)-1].Detail, "redactions") {
		t.Fatalf("delivered detail = %q", d[len(d)-1].Detail)
	}
}

func TestApprovedAndEditedAnswersAreRedacted(t *testing.T) {
	for name, final := range map[string]string{
		"approved as drafted": secretText(),
		"edited by the owner": "Owner says: use " + leakAWS + " and " + leakJWT + " and " + leakCard + "\n" + leakPEM,
	} {
		t.Run(name, func(t *testing.T) {
			r := newExRig(t, modes)
			r.ag.ans.Text = secretText()
			cl := r.client(t, knownToken)
			task := r.ask(t, cl, "decisions", "q")
			if strings.Contains(taskJSON(t, task), leakAWS) {
				t.Fatal("draft leaked while pending")
			}
			if err := r.ap.Resolve(task.ID, true, final); err != nil {
				t.Fatal(err)
			}
			done, err := follow(cl, task)
			if err != nil {
				t.Fatal(err)
			}
			assertClean(t, r, done, "aws_key", "jwt", "card_number", "private_key")
		})
	}
}

func TestRedactionFailureBlocksTheAnswer(t *testing.T) {
	const bad = "\xff\xfe not valid UTF-8 " // the redactor refuses text it cannot read
	assertBlocked := func(t *testing.T, r *exRig, task *a2a.Task) {
		t.Helper()
		if task.Status.State != a2a.TaskStateFailed {
			t.Fatalf("state = %s, want failed", task.Status.State)
		}
		if len(task.Artifacts) != 0 {
			t.Fatalf("artifacts sent: %v", task.Artifacts)
		}
		js := taskJSON(t, task)
		if strings.Contains(js, "not valid UTF-8") || strings.Contains(js, leakAWS) {
			t.Fatalf("answer text reached the asker: %s", js)
		}
		id := string(task.ID)
		var sawFailed bool
		for _, e := range r.audit.detailsFor(id) {
			if e.Event == store.EventDelivered && strings.Contains(e.Detail, "completed") {
				t.Fatalf("recorded as delivered: %+v", e)
			}
			if e.Event == store.EventFailed {
				sawFailed = true
				if e.Detail != `{"reason":"redaction_failed"}` {
					t.Fatalf("failed detail = %q", e.Detail)
				}
			}
		}
		if !sawFailed {
			t.Fatalf("no failed event: %v", r.audit.eventsFor(id))
		}
		if req, _ := r.audit.request(id); req.FinalText != "" || req.State != store.StateFailed {
			t.Fatalf("request = %+v", req)
		}
	}

	t.Run("auto answer", func(t *testing.T) {
		r := newExRig(t, modes)
		r.ag.ans.Text = leakAWS + bad
		task := r.ask(t, r.client(t, knownToken), "status", "q")
		assertBlocked(t, r, task)
	})

	t.Run("owner-edited answer", func(t *testing.T) {
		r := newExRig(t, modes)
		cl := r.client(t, knownToken)
		task := r.ask(t, cl, "decisions", "q")
		if err := r.ap.Resolve(task.ID, true, leakAWS+bad); err != nil {
			t.Fatal(err)
		}
		done, err := follow(cl, task)
		if err != nil {
			t.Fatal(err)
		}
		assertBlocked(t, r, done)
	})
}
