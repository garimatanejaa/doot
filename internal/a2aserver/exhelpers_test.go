package a2aserver_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"doot/internal/a2aserver"
	"doot/internal/agent"
	"doot/internal/policy"
	"doot/internal/store"
)

const otherToken = "tok-other-0123456789abcdefghijklmnopqrs"

// CallerByID lets fakeCallers back a real policy.Gate.
func (f *fakeCallers) CallerByID(_ context.Context, id string) (store.Caller, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return store.Caller{}, f.err
	}
	for _, c := range f.byHash {
		if c.ID == id {
			return c, nil
		}
	}
	return store.Caller{}, store.ErrNotFound
}

// fakeGate answers from a table keyed "callerID|topic"; anything else is never.
type fakeGate struct {
	mu    sync.Mutex
	modes map[string]policy.Mode
	asked [][2]string
	err   error
}

func (g *fakeGate) Decide(_ context.Context, callerID, topic string) (policy.Mode, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, [2]string{callerID, topic})
	if g.err != nil {
		return policy.ModeNever, g.err
	}
	if m, ok := g.modes[callerID+"|"+topic]; ok {
		return m, nil
	}
	return policy.ModeNever, nil
}

func (g *fakeGate) lastAsked() [][2]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([][2]string(nil), g.asked...)
}

type agentCall struct{ Topic, Question string }

// fakeAgent is an Answerer that records its calls.
type fakeAgent struct {
	mu    sync.Mutex
	calls []agentCall
	ans   agent.Answer
	err   error
	delay time.Duration
}

func (a *fakeAgent) Answer(ctx context.Context, topic, question string) (agent.Answer, error) {
	a.mu.Lock()
	a.calls = append(a.calls, agentCall{topic, question})
	ans, err, d := a.ans, a.err, a.delay
	a.mu.Unlock()
	if d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return agent.Answer{}, ctx.Err()
		}
	}
	return ans, err
}

func (a *fakeAgent) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

func (a *fakeAgent) last() agentCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls[len(a.calls)-1]
}

type exRig struct {
	srv     *httptest.Server
	callers *fakeCallers
	gate    *fakeGate
	ag      *fakeAgent
	ap      *memApprovals
	audit   *memAudit
}

const draftText = "DRAFT: the launch is planned for June"

func newExRig(t *testing.T, modes map[string]policy.Mode) *exRig {
	t.Helper()
	r := &exRig{
		callers: newFakeCallers(),
		gate:    &fakeGate{modes: modes},
		ag: &fakeAgent{ans: agent.Answer{
			Text:    draftText,
			Sources: []agent.Source{{Path: "a.md", UpdatedAt: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}},
		}},
		ap:    newMemApprovals(10),
		audit: newMemAudit(),
	}
	r.callers.add("caller-2", "Other", otherToken)
	srv, err := startWith(func(u string) a2aserver.Options {
		o := testOptions(u, r.callers)
		o.Gate = r.gate
		o.Answerer = r.ag
		o.Approvals = r.ap
		o.Audit = r.audit
		return o
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	r.srv = srv
	return r
}

func (r *exRig) client(t *testing.T, token string) *a2aclient.Client {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	card, err := agentcard.DefaultResolver.Resolve(c, r.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := a2aclient.NewFromCard(c, card, a2aclient.WithJSONRPCTransport(authedClient(r.srv, token)))
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func callCtx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

// ask sends a question tagged with skill (topic). skill == nil sends no skill metadata.
func (r *exRig) ask(t *testing.T, cl *a2aclient.Client, skill any, question string) *a2a.Task {
	t.Helper()
	task, err := r.tryAsk(cl, skill, question)
	if err != nil {
		t.Fatalf("send failed: %v", err)
	}
	return task
}

func (r *exRig) tryAsk(cl *a2aclient.Client, skill any, question string) (*a2a.Task, error) {
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(question))
	if skill != nil {
		msg.Metadata = map[string]any{"skill": skill}
	}
	res, err := cl.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		return nil, err
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		return nil, errNotTask
	}
	return task, nil
}

type constErr string

func (e constErr) Error() string { return string(e) }

const errNotTask = constErr("result was a bare message, not a task")

// follow sends a follow-up message on an existing task.
func follow(cl *a2aclient.Client, task *a2a.Task) (*a2a.Task, error) {
	msg := a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("any update?"))
	res, err := cl.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		return nil, err
	}
	t, ok := res.(*a2a.Task)
	if !ok {
		return nil, errNotTask
	}
	return t, nil
}

// taskText gathers every text the asker can see on a task.
func taskText(task *a2a.Task) string {
	var b strings.Builder
	if task.Status.Message != nil {
		for _, p := range task.Status.Message.Parts {
			b.WriteString(p.Text())
			b.WriteString("\n")
		}
	}
	for _, a := range task.Artifacts {
		for _, p := range a.Parts {
			b.WriteString(p.Text())
			b.WriteString("\n")
		}
	}
	return b.String()
}

func taskJSON(t *testing.T, task *a2a.Task) string {
	t.Helper()
	b, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
