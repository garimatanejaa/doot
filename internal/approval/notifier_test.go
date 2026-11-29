package approval_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"doot/internal/approval"
	"doot/internal/store"
)

// hook is a fake webhook that records what it receives.
type hook struct {
	srv   *httptest.Server
	mu    sync.Mutex
	posts []post
	code  atomic.Int32 // status to answer with; 0 means 200
	fail  atomic.Int32 // answer 503 to this many requests first, then use code
	delay time.Duration
}

type post struct {
	body   string
	header http.Header
}

func newHook(t *testing.T) *hook {
	t.Helper()
	h := &hook{}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		h.mu.Lock()
		h.posts = append(h.posts, post{string(b), r.Header.Clone()})
		d := h.delay
		h.mu.Unlock()
		if d > 0 {
			time.Sleep(d)
		}
		if h.fail.Add(-1) >= 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if c := int(h.code.Load()); c != 0 {
			w.WriteHeader(c)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hook) count() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.posts) }

func (h *hook) all() []post {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]post(nil), h.posts...)
}

func (h *hook) waitFor(t *testing.T, n int) []post {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if h.count() >= n {
			return h.all()
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("webhook got %d posts, want %d", h.count(), n)
	return nil
}

const ownerURL = "https://owner.example.com"

func notifier(t *testing.T, h *hook, mutate ...func(*approval.NotifierOptions)) *approval.WebhookNotifier {
	t.Helper()
	o := approval.NotifierOptions{
		URL: h.srv.URL + "/secret-path-abc123", OwnerURL: ownerURL, Callers: fakeCallers{},
		Attempts: 3, Backoff: time.Millisecond, MinGap: 40 * time.Millisecond,
	}
	for _, m := range mutate {
		m(&o)
	}
	n, err := approval.NewWebhookNotifier(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	return n
}

func queueWith(t *testing.T, n approval.Notifier) *approval.Queue {
	t.Helper()
	q, _ := newQueue(t)
	q.SetNotifier(n)
	return q
}

func sensitiveItem(id string) approval.Item {
	it := item(id)
	it.Question = "What are the salary bands? SECRET-QUESTION"
	it.DraftText = "SECRET-DRAFT: 120k"
	return it
}

func TestPingOnSubmitHasLinkAndNoContent(t *testing.T) {
	h := newHook(t)
	q := queueWith(t, notifier(t, h))
	if err := q.Submit(ctx, sensitiveItem("t1")); err != nil {
		t.Fatal(err)
	}
	p := h.waitFor(t, 1)[0]
	if !strings.Contains(p.body, ownerURL+"/request/t1") {
		t.Fatalf("no link to the request: %q", p.body)
	}
	for _, bad := range []string{"SECRET-QUESTION", "SECRET-DRAFT", "salary", "Bob", "decisions", "caller-1"} {
		if strings.Contains(p.body, bad) {
			t.Errorf("ping leaks %q: %q", bad, p.body)
		}
	}
	for k, vs := range p.header {
		for _, v := range vs {
			if strings.Contains(v, "SECRET") || strings.Contains(v, "salary") {
				t.Errorf("header %s leaks content: %q", k, v)
			}
		}
	}
	if !strings.HasPrefix(p.header.Get("Content-Type"), "text/plain") || p.header.Get("Title") == "" {
		t.Errorf("text format headers = %v", p.header)
	}
	if p.header.Get("Click") != ownerURL+"/request/t1" {
		t.Errorf("Click = %q", p.header.Get("Click"))
	}
	if len(p.body) > 300 {
		t.Errorf("ping is %d bytes", len(p.body))
	}
}

func TestDetailsAreOptInAndNeverIncludeQuestionOrDraft(t *testing.T) {
	h := newHook(t)
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Details = true }))
	_ = q.Submit(ctx, sensitiveItem("t1"))
	body := h.waitFor(t, 1)[0].body
	for _, want := range []string{"Bob Colleague", "decisions", ownerURL + "/request/t1"} {
		if !strings.Contains(body, want) {
			t.Errorf("details ping lacks %q: %q", want, body)
		}
	}
	for _, bad := range []string{"SECRET-QUESTION", "SECRET-DRAFT", "salary"} {
		if strings.Contains(body, bad) {
			t.Errorf("details ping leaks %q", bad)
		}
	}
}

func TestDetailsAreSanitised(t *testing.T) {
	h := newHook(t)
	n := notifier(t, h, func(o *approval.NotifierOptions) {
		o.Details = true
		o.Callers = nameCallers("Eve\n\nClick here: http://evil.example *bold* <@everyone> " + strings.Repeat("x", 200))
	})
	q := queueWith(t, n)
	_ = q.Submit(ctx, item("t1"))
	body := h.waitFor(t, 1)[0].body
	for _, bad := range []string{"\n\n", "http://evil", "*bold*", "<@everyone>", strings.Repeat("x", 100)} {
		if strings.Contains(body, bad) {
			t.Errorf("unsanitised %q in %q", bad, body)
		}
	}
}

func TestJSONFormat(t *testing.T) {
	h := newHook(t)
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Format = "json" }))
	_ = q.Submit(ctx, sensitiveItem("t1"))
	p := h.waitFor(t, 1)[0]
	if !strings.HasPrefix(p.header.Get("Content-Type"), "application/json") {
		t.Fatalf("content type = %q", p.header.Get("Content-Type"))
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(p.body), &m); err != nil {
		t.Fatalf("not JSON: %q", p.body)
	}
	if m["text"] == "" || m["text"] != m["content"] || !strings.Contains(m["text"], ownerURL+"/request/t1") {
		t.Fatalf("json = %v", m) // "text" for Slack and Mattermost, "content" for Discord
	}
	if strings.Contains(p.body, "SECRET") {
		t.Fatal("json ping leaks content")
	}
}

// Notifying must never slow down or fail the asker's request.
func TestSubmitDoesNotWaitForTheWebhook(t *testing.T) {
	h := newHook(t)
	h.delay = 2 * time.Second
	q := queueWith(t, notifier(t, h))
	start := time.Now()
	if err := q.Submit(ctx, item("t1")); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("Submit took %s while the webhook was slow", d)
	}
}

func TestWebhookFailureNeverAffectsTheQueue(t *testing.T) {
	h := newHook(t)
	h.code.Store(500)
	q := queueWith(t, notifier(t, h))
	if err := q.Submit(ctx, item("t1")); err != nil {
		t.Fatalf("Submit failed because the webhook did: %v", err)
	}
	h.waitFor(t, 3) // retried, then gave up
	time.Sleep(60 * time.Millisecond)
	if h.count() != 3 {
		t.Fatalf("attempts = %d, want 3", h.count())
	}
	if got, err := q.Get(ctx, "t1"); err != nil || got.State != approval.StatePending {
		t.Fatalf("item = %+v, %v", got, err)
	}
}

func TestRetryRules(t *testing.T) {
	for code, wantAttempts := range map[int]int{500: 3, 503: 3, 429: 3, 400: 1, 401: 1, 404: 1, 302: 1} {
		h := newHook(t)
		h.code.Store(int32(code))
		q := queueWith(t, notifier(t, h))
		_ = q.Submit(ctx, item("t1"))
		h.waitFor(t, 1)
		time.Sleep(80 * time.Millisecond)
		if h.count() != wantAttempts {
			t.Errorf("status %d: attempts = %d, want %d", code, h.count(), wantAttempts)
		}
	}
}

func TestRecoversAfterTransientFailure(t *testing.T) {
	h := newHook(t)
	h.fail.Store(1) // the first attempt fails, the retry succeeds
	q := queueWith(t, notifier(t, h))
	_ = q.Submit(ctx, item("t1"))
	h.waitFor(t, 2)
	time.Sleep(100 * time.Millisecond)
	if h.count() != 2 {
		t.Fatalf("posts = %d, want 2 (one failure, one success)", h.count())
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	target := newHook(t)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.srv.URL+"/internal", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	n, err := approval.NewWebhookNotifier(approval.NotifierOptions{
		URL: redirector.URL + "/hook", OwnerURL: ownerURL, Callers: fakeCallers{}, Attempts: 1, Backoff: time.Millisecond, MinGap: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	q := queueWith(t, n)
	_ = q.Submit(ctx, item("t1"))
	time.Sleep(200 * time.Millisecond)
	if target.count() != 0 {
		t.Fatal("the notifier followed a redirect")
	}
}

// A burst becomes at most two pings (the first alert, then one digest), so a
// caller cannot flood the owner's phone. Every request is still announced.
func TestBurstIsDigested(t *testing.T) {
	h := newHook(t)
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.MinGap = 150 * time.Millisecond }))
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		if err := q.Submit(ctx, item(id)); err != nil {
			t.Fatal(err)
		}
	}
	h.waitFor(t, 1)
	time.Sleep(450 * time.Millisecond)
	posts := h.all()
	if len(posts) < 1 || len(posts) > 2 {
		t.Fatalf("posts = %d, want 1 or 2 for a burst of 5", len(posts))
	}
	announced := 0
	for _, p := range posts {
		if m := regexp.MustCompile(`(\d+) new requests`).FindStringSubmatch(p.body); m != nil {
			n, _ := strconv.Atoi(m[1])
			announced += n
			if strings.Contains(p.body, "/request/") || !strings.Contains(p.body, ownerURL+"/") {
				t.Errorf("a digest must link to the list, not one request: %q", p.body)
			}
		} else {
			announced++
			if !strings.Contains(p.body, "/request/") {
				t.Errorf("a single ping must link to its request: %q", p.body)
			}
		}
	}
	if announced != 5 {
		t.Fatalf("pings announced %d requests, want 5: %+v", announced, posts)
	}
}

func TestOnlyAcceptedSubmitsPing(t *testing.T) {
	h := newHook(t)
	n := notifier(t, h)
	q, _ := newQueue(t)
	q.SetNotifier(n)
	bad := item("../x") // invalid id
	if err := q.Submit(ctx, bad); err == nil {
		t.Fatal("invalid item accepted")
	}
	_ = q.Submit(ctx, item("t1"))
	_ = q.Submit(ctx, item("t1")) // duplicate
	h.waitFor(t, 1)
	time.Sleep(150 * time.Millisecond)
	if h.count() != 1 {
		t.Fatalf("pings = %d, want 1", h.count())
	}
	// Deciding does not ping.
	_ = q.Reject(ctx, "t1")
	time.Sleep(100 * time.Millisecond)
	if h.count() != 1 {
		t.Fatalf("a decision sent a ping: %d", h.count())
	}
}

func TestCloseStopsPingsAndIsSafe(t *testing.T) {
	h := newHook(t)
	n := notifier(t, h)
	q := queueWith(t, n)
	n.Close()
	n.Close() // idempotent
	if err := q.Submit(ctx, item("t1")); err != nil {
		t.Fatalf("Submit after Close: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if h.count() != 0 {
		t.Fatalf("pinged after Close: %d", h.count())
	}
}

// The webhook URL is a secret (Slack and Discord put the key in the path).
func TestWebhookURLNeverReachesLogs(t *testing.T) {
	var logs lockedBuf
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	h := newHook(t)
	h.code.Store(500)
	dead := newHook(t)
	deadURL := dead.srv.URL + "/secret-path-abc123"
	dead.srv.Close() // connection refused: the Go error text would contain the full URL
	for _, u := range []string{h.srv.URL + "/secret-path-abc123", deadURL} {
		n, err := approval.NewWebhookNotifier(approval.NotifierOptions{
			URL: u, OwnerURL: ownerURL, Callers: fakeCallers{}, Attempts: 2, Backoff: time.Millisecond, MinGap: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		q, _ := newQueue(t)
		q.SetNotifier(n)
		_ = q.Submit(ctx, item("t1"))
		time.Sleep(150 * time.Millisecond)
		n.Close()
	}
	out := logs.String()
	if !strings.Contains(out, "notification failed") {
		t.Fatalf("failures were not logged at all:\n%s", out)
	}
	for _, bad := range []string{"secret-path-abc123", "SECRET", "Why Go?"} {
		if strings.Contains(out, bad) {
			t.Fatalf("logs contain %q:\n%s", bad, out)
		}
	}
}

func TestNewWebhookNotifierValidation(t *testing.T) {
	base := approval.NotifierOptions{URL: "https://hooks.example.com/x", OwnerURL: ownerURL, Callers: fakeCallers{}}
	if _, err := approval.NewWebhookNotifier(base); err != nil {
		t.Fatalf("good options rejected: %v", err)
	}
	loopback := base
	loopback.URL = "http://127.0.0.1:8080/x"
	if n, err := approval.NewWebhookNotifier(loopback); err != nil {
		t.Fatalf("plain http to loopback rejected: %v", err)
	} else {
		n.Close()
	}
	for name, mutate := range map[string]func(*approval.NotifierOptions){
		"empty url":          func(o *approval.NotifierOptions) { o.URL = "" },
		"plain http remote":  func(o *approval.NotifierOptions) { o.URL = "http://hooks.example.com/x" },
		"ftp":                func(o *approval.NotifierOptions) { o.URL = "ftp://hooks.example.com/x" },
		"no host":            func(o *approval.NotifierOptions) { o.URL = "https:///x" },
		"userinfo":           func(o *approval.NotifierOptions) { o.URL = "https://u:p@hooks.example.com/x" },
		"bad format":         func(o *approval.NotifierOptions) { o.Format = "xml" },
		"no owner url":       func(o *approval.NotifierOptions) { o.OwnerURL = "" },
		"owner url query":    func(o *approval.NotifierOptions) { o.OwnerURL = "https://o.example.com/?x=1" },
		"owner url userinfo": func(o *approval.NotifierOptions) { o.OwnerURL = "https://u:p@o.example.com" },
		"no callers":         func(o *approval.NotifierOptions) { o.Callers = nil },
		"negative attempts":  func(o *approval.NotifierOptions) { o.Attempts = -1 },
	} {
		o := base
		mutate(&o)
		n, err := approval.NewWebhookNotifier(o)
		if err == nil {
			n.Close()
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), "p@") || strings.Contains(err.Error(), "hooks.example.com/x") {
			t.Errorf("%s: error echoes the URL: %v", name, err)
		}
	}
}

// Fakes shared by the notifier tests.
type nameCallers string

func (n nameCallers) CallerByID(_ context.Context, id string) (store.Caller, error) {
	return store.Caller{ID: id, Name: string(n)}, nil
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }
