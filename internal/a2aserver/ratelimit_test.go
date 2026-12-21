package a2aserver_test

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"doot/internal/a2aserver"
	"doot/internal/policy"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// newBounded builds a rig with the real executor and tunable limits.
func newBounded(t *testing.T, clock *fakeClock, mutate func(*a2aserver.Options)) *exRig {
	t.Helper()
	r := &exRig{callers: newFakeCallers(), gate: &fakeGate{modes: modes}, audit: newMemAudit()}
	r.ag = newExRig(t, modes).ag
	r.callers.add("caller-2", "Other", otherToken)
	r.gate.modes = map[string]policy.Mode{
		knownID + "|status": policy.ModeAuto, knownID + "|decisions": policy.ModeAsk,
		"caller-2|status": policy.ModeAuto, "caller-2|decisions": policy.ModeAsk,
	}
	// Approvals live as long as the tasks they belong to.
	var probe a2aserver.Options
	if mutate != nil {
		mutate(&probe)
	}
	ttl := probe.TaskTTL
	if ttl == 0 {
		ttl = a2aserver.DefaultTaskTTL
	}
	r.ap = newMemApprovalsWith(100, ttl, clock.Now)
	srv, err := startWith(func(u string) a2aserver.Options {
		o := testOptions(u, r.callers)
		o.Gate, o.Answerer, o.Approvals, o.Now, o.Audit = r.gate, r.ag, r.ap, clock.Now, r.audit
		if mutate != nil {
			mutate(&o)
		}
		return o
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	r.srv = srv
	return r
}

func newQuestion(t *testing.T) string {
	t.Helper()
	return `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}],"metadata":{"skill":"status"}}}}`
}

func TestRateLimitPerCaller(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.RatePerHour = 3 })
	post := func(token string) *http.Response {
		resp, _ := r.rawPost(t, token, strings.NewReader(newQuestion(t)), false)
		return resp
	}
	for i := 0; i < 3; i++ {
		if resp := post(knownToken); resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d = %d", i+1, resp.StatusCode)
		}
	}
	resp := post(knownToken)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("4th request = %d, want 429", resp.StatusCode)
	}
	if ra, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || ra < 1 || ra > 3600 {
		t.Fatalf("Retry-After = %q", resp.Header.Get("Retry-After"))
	}
	if r.ag.count() != 3 {
		t.Fatalf("agent calls = %d, want 3 (the refused one must not reach it)", r.ag.count())
	}
	// Another caller has their own allowance.
	if resp := post(otherToken); resp.StatusCode != http.StatusOK {
		t.Fatalf("other caller = %d", resp.StatusCode)
	}
}

func TestRateLimitWindowSlidesAndRefusalsDoNotExtendIt(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.RatePerHour = 2 })
	post := func() int {
		resp, _ := r.rawPost(t, knownToken, strings.NewReader(newQuestion(t)), false)
		return resp.StatusCode
	}
	post() // t = 0
	clock.Advance(30 * time.Minute)
	post()                   // t = 30m
	for i := 0; i < 5; i++ { // hammering while limited must not push the window out
		clock.Advance(time.Minute)
		if got := post(); got != http.StatusTooManyRequests {
			t.Fatalf("limited request = %d", got)
		}
	}
	clock.Advance(26 * time.Minute) // t = 61m: the first request has left the window
	if got := post(); got != http.StatusOK {
		t.Fatalf("after the window slid = %d, want 200", got)
	}
	if got := post(); got != http.StatusTooManyRequests { // the 30m one is still inside
		t.Fatalf("second after slide = %d, want 429", got)
	}
}

// The limiter and the A2A SDK must read a request the same way. Each of these
// asks a new question, whatever it looks like at first.
func TestOddRequestsStillCountAsQuestions(t *testing.T) {
	msg := `{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}],"metadata":{"skill":"status"}}}`
	head := `{"jsonrpc":"2.0","id":1,"method":"SendMessage",`
	for name, body := range map[string]string{
		"params twice":            head + `"params":{"message":{"taskId":"x"}},"params":` + msg + `}`,
		"params of another type":  head + `"params":7,"params":` + msg + `}`,
		"task id of another type": head + `"params":{"message":{"taskId":5}},"params":` + msg + `}`,
		"method twice":            `{"jsonrpc":"2.0","id":1,"method":"GetTask","method":"SendMessage","params":` + msg + `}`,
		"capital letters":         `{"jsonrpc":"2.0","id":1,"METHOD":"SendMessage","PARAMS":` + msg + `}`,
		"empty task id":           head + `"params":{"message":{"taskId":"","messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}],"metadata":{"skill":"status"}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newBounded(t, newClock(), func(o *a2aserver.Options) { o.RatePerHour = 2 })
			for range 6 {
				r.rawPost(t, knownToken, strings.NewReader(body), false)
			}
			if n := r.ag.count(); n > 2 {
				t.Fatalf("the agent answered %d questions at 2 an hour", n)
			}
			if resp, _ := r.rawPost(t, knownToken, strings.NewReader(newQuestion(t)), false); resp.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("a normal question after those = %d, want 429", resp.StatusCode)
			}
		})
	}
}

// Polling and follow-ups are how the asker collects an answer; they are free.
func TestFollowUpsAndPollingAreNotRateLimited(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.RatePerHour = 1 })
	cl := r.client(t, knownToken)
	task := r.ask(t, cl, "decisions", "q")
	for i := 0; i < 10; i++ {
		if _, err := follow(cl, task); err != nil {
			t.Fatalf("follow-up %d: %v", i, err)
		}
	}
	if _, err := r.tryAsk(cl, "decisions", "another question"); err == nil {
		t.Fatal("a second new question was allowed at 1/hour")
	}
}

func TestUnauthenticatedRequestsDoNotUseUpAnyCallersAllowance(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.RatePerHour = 1 })
	for i := 0; i < 5; i++ {
		resp, _ := r.rawPost(t, "wrong-token", strings.NewReader(newQuestion(t)), false)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	}
	if resp, _ := r.rawPost(t, knownToken, strings.NewReader(newQuestion(t)), false); resp.StatusCode != http.StatusOK {
		t.Fatalf("real caller = %d", resp.StatusCode)
	}
}

func TestRateLimitDefaultAndValidation(t *testing.T) {
	if a2aserver.DefaultRatePerHour < 1 || a2aserver.DefaultRatePerHour > 600 {
		t.Fatalf("DefaultRatePerHour = %d", a2aserver.DefaultRatePerHour)
	}
	clock := newClock()
	r := newBounded(t, clock, nil) // RatePerHour unset: the default applies
	var last int
	for i := 0; i <= a2aserver.DefaultRatePerHour; i++ {
		resp, _ := r.rawPost(t, knownToken, strings.NewReader(newQuestion(t)), false)
		last = resp.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("request %d = %d, want 429", a2aserver.DefaultRatePerHour+1, last)
	}
	o := testOptions("https://h.example.com", newFakeCallers())
	o.RatePerHour = -1
	if _, err := a2aserver.New(o); err == nil {
		t.Fatal("negative rate accepted")
	}
}
