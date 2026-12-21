package approval_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"doot/internal/approval"
	"doot/internal/store"
)

const ownerToken = "owner-token-0123456789abcdefghijklmnopqrstuv"

type fakeCallers struct{}

func (fakeCallers) CallerByID(_ context.Context, id string) (store.Caller, error) {
	if id == "caller-1" {
		return store.Caller{ID: id, Name: "Bob Colleague"}, nil
	}
	return store.Caller{}, store.ErrNotFound
}

type pageRig struct {
	q   *approval.Queue
	srv *httptest.Server
}

func newPage(t *testing.T) *pageRig {
	t.Helper()
	q, _ := newQueue(t)
	h, err := approval.NewHandler(q, fakeCallers{}, ownerToken)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &pageRig{q: q, srv: srv}
}

type resp struct {
	*http.Response
	body string
}

// do sends a request; creds "" means no Authorization header.
func (p *pageRig) do(t *testing.T, method, path string, form url.Values, user, pass string) resp {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, p.srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return resp{r, string(b)}
}

func (p *pageRig) owner(t *testing.T, method, path string, form url.Values) resp {
	return p.do(t, method, path, form, "owner", ownerToken)
}

var csrfRE = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func csrfFor(t *testing.T, p *pageRig, id string) string {
	t.Helper()
	r := p.owner(t, http.MethodGet, "/request/"+id, nil)
	m := csrfRE.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatalf("no csrf token on the detail page:\n%s", r.body)
	}
	return m[1]
}

func TestEveryRouteRequiresOwnerAuth(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	routes := []struct{ method, path string }{
		{"GET", "/"}, {"GET", "/request/t1"}, {"POST", "/request/t1/approve"}, {"POST", "/request/t1/reject"},
		{"GET", "/nothing"}, {"GET", "/request/missing"}, {"DELETE", "/"}, {"GET", "/favicon.ico"},
	}
	creds := map[string][2]string{
		"none":         {"", ""},
		"wrong token":  {"owner", "not-the-token"},
		"wrong user":   {"admin", ownerToken},
		"empty user":   {"", ownerToken},
		"token prefix": {"owner", ownerToken[:20]},
		"token plus":   {"owner", ownerToken + "x"},
	}
	for _, rt := range routes {
		for name, c := range creds {
			var form url.Values
			if rt.method == "POST" {
				form = url.Values{"text": {"x"}, "csrf": {"x"}}
			}
			r := p.do(t, rt.method, rt.path, form, c[0], c[1])
			if r.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s %s with %s = %d, want 401", rt.method, rt.path, name, r.StatusCode)
			}
			if !strings.HasPrefix(r.Header.Get("WWW-Authenticate"), "Basic") {
				t.Errorf("%s %s: WWW-Authenticate = %q", rt.method, rt.path, r.Header.Get("WWW-Authenticate"))
			}
			if strings.Contains(r.body, "Why Go?") {
				t.Errorf("%s %s leaks content to an unauthenticated caller", rt.method, rt.path)
			}
		}
	}
	if got, _ := p.q.Get(ctx, "t1"); got.State != approval.StatePending {
		t.Fatal("an unauthenticated request changed the queue")
	}
}

func TestNewHandlerRejectsWeakToken(t *testing.T) {
	q, _ := newQueue(t)
	for _, tok := range []string{"", "short", strings.Repeat("a", 31)} {
		if _, err := approval.NewHandler(q, fakeCallers{}, tok); err == nil {
			t.Errorf("token %q accepted", tok)
		}
	}
	if _, err := approval.NewHandler(q, nil, ownerToken); err == nil {
		t.Error("nil callers accepted")
	}
}

func TestListShowsPendingAndRecent(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	done := item("t2")
	done.Question = "Already handled question"
	_ = p.q.Submit(ctx, done)
	_ = p.q.Reject(ctx, "t2")

	r := p.owner(t, http.MethodGet, "/", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", r.StatusCode)
	}
	for _, want := range []string{"Why Go?", "Bob Colleague", "decisions", "/request/t1", "Already handled question", "rejected"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("list lacks %q:\n%s", want, r.body)
		}
	}
}

func TestListWhenEmpty(t *testing.T) {
	p := newPage(t)
	r := p.owner(t, http.MethodGet, "/", nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(r.body), "nothing waiting") {
		t.Fatalf("status=%d body=%s", r.StatusCode, r.body)
	}
}

func TestDetailShowsDraftSourcesAndForms(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	r := p.owner(t, http.MethodGet, "/request/t1", nil)
	for _, want := range []string{"Why Go?", "DRAFT: because it is simple", "a.md", "2026-03-01", "Bob Colleague",
		`/request/t1/approve`, `/request/t1/reject`, "<textarea"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("detail lacks %q", want)
		}
	}
}

func TestDraftWithoutSourcesIsFlagged(t *testing.T) {
	p := newPage(t)
	it := item("t1")
	it.DraftSources = nil
	_ = p.q.Submit(ctx, it)
	r := p.owner(t, http.MethodGet, "/request/t1", nil)
	if !strings.Contains(strings.ToLower(r.body), "not based on any note") {
		t.Fatalf("an ungrounded draft is not flagged:\n%s", r.body)
	}
}

// Questions and drafts are untrusted text: they must never become markup.
func TestUntrustedTextIsEscapedAndHeadersAreStrict(t *testing.T) {
	p := newPage(t)
	it := item("t1")
	it.Question = `<script>alert("q")</script><img src=x onerror=alert(1)>`
	it.DraftText = `</textarea><script>alert("d")</script>`
	it.DraftSources = []approval.Source{{Path: `<b>evil</b>.md`, UpdatedAt: item("x").DraftSources[0].UpdatedAt}}
	_ = p.q.Submit(ctx, it)

	for _, path := range []string{"/", "/request/t1"} {
		r := p.owner(t, http.MethodGet, path, nil)
		for _, bad := range []string{`<script>alert`, `<img src=x`, `<b>evil</b>`, `</textarea><script>`} {
			if strings.Contains(r.body, bad) {
				t.Errorf("%s: unescaped %q in\n%s", path, bad, r.body)
			}
		}
		csp := r.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") && strings.Contains(csp, "unsafe-eval") {
			t.Errorf("%s: CSP = %q", path, csp)
		}
		if strings.Contains(csp, "'unsafe-inline'") && strings.Contains(csp, "script") {
			t.Errorf("%s: CSP allows inline script: %q", path, csp)
		}
		for h, want := range map[string]string{
			"X-Content-Type-Options": "nosniff", "Cache-Control": "no-store", "Referrer-Policy": "no-referrer",
			"X-Frame-Options": "DENY",
		} {
			if r.Header.Get(h) != want {
				t.Errorf("%s: %s = %q", path, h, r.Header.Get(h))
			}
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s: content type %q", path, r.Header.Get("Content-Type"))
		}
	}
}

func TestApproveUnchangedDraft(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	csrf := csrfFor(t, p, "t1")
	r := p.owner(t, http.MethodPost, "/request/t1/approve", url.Values{"text": {"DRAFT: because it is simple"}, "csrf": {csrf}})
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/" {
		t.Fatalf("status=%d location=%q", r.StatusCode, r.Header.Get("Location"))
	}
	got, _ := p.q.Get(ctx, "t1")
	if got.Verdict != approval.VerdictApproved || got.FinalText != "DRAFT: because it is simple" {
		t.Fatalf("got %+v", got)
	}
}

func TestApproveWithEdit(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	csrf := csrfFor(t, p, "t1")
	r := p.owner(t, http.MethodPost, "/request/t1/approve", url.Values{"text": {"Edited by the owner."}, "csrf": {csrf}})
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d", r.StatusCode)
	}
	got, _ := p.q.Get(ctx, "t1")
	if got.Verdict != approval.VerdictEdited || got.FinalText != "Edited by the owner." {
		t.Fatalf("got %+v", got)
	}
}

func TestRejectViaPage(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	csrf := csrfFor(t, p, "t1")
	r := p.owner(t, http.MethodPost, "/request/t1/reject", url.Values{"csrf": {csrf}})
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d", r.StatusCode)
	}
	if got, _ := p.q.Get(ctx, "t1"); got.Verdict != approval.VerdictRejected {
		t.Fatalf("got %+v", got)
	}
}

// A page on another site cannot make the owner's browser decide anything.
func TestDecisionsNeedAValidCSRFToken(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	_ = p.q.Submit(ctx, item("t2"))
	other := csrfFor(t, p, "t2") // a real token, but for another request

	for name, csrf := range map[string]string{"missing": "", "garbage": "abc", "other request's": other} {
		for _, action := range []string{"approve", "reject"} {
			r := p.owner(t, http.MethodPost, "/request/t1/"+action, url.Values{"text": {"x"}, "csrf": {csrf}})
			if r.StatusCode != http.StatusForbidden {
				t.Errorf("%s csrf on %s = %d, want 403", name, action, r.StatusCode)
			}
		}
	}
	if got, _ := p.q.Get(ctx, "t1"); got.State != approval.StatePending {
		t.Fatal("a request without a valid token changed the queue")
	}
	// A token is not valid for approve on a differently-keyed handler either.
	q2, _ := newQueue(t)
	_ = q2.Submit(ctx, item("t1"))
	h2, _ := approval.NewHandler(q2, fakeCallers{}, strings.Repeat("z", 40))
	srv2 := httptest.NewServer(h2)
	defer srv2.Close()
	req, _ := http.NewRequest("POST", srv2.URL+"/request/t1/approve", strings.NewReader(url.Values{"text": {"x"}, "csrf": {csrfFor(t, p, "t1")}}.Encode()))
	req.SetBasicAuth("owner", strings.Repeat("z", 40))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusForbidden {
		t.Fatalf("token from another deployment accepted: %d", r2.StatusCode)
	}
}

func TestBadRequestsLeaveTheQueueAlone(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	csrf := csrfFor(t, p, "t1")

	if r := p.owner(t, http.MethodPost, "/request/t1/approve", url.Values{"text": {"   "}, "csrf": {csrf}}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("empty text = %d, want 400", r.StatusCode)
	}
	long := strings.Repeat("x", approval.MaxFinalTextRunes+1)
	if r := p.owner(t, http.MethodPost, "/request/t1/approve", url.Values{"text": {long}, "csrf": {csrf}}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("long text = %d, want 400", r.StatusCode)
	}
	huge := strings.Repeat("x", 1<<20)
	if r := p.owner(t, http.MethodPost, "/request/t1/approve", url.Values{"text": {huge}, "csrf": {csrf}}); r.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("huge body = %d, want 413", r.StatusCode)
	}
	for _, path := range []string{"/request/missing", "/request/..%2Fx", "/request/" + strings.Repeat("a", 200)} {
		if r := p.owner(t, http.MethodGet, path, nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, r.StatusCode)
		}
	}
	if r := p.owner(t, http.MethodPost, "/request/missing/reject", url.Values{"csrf": {"x"}}); r.StatusCode != http.StatusForbidden && r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown request reject = %d", r.StatusCode)
	}
	// Actions must be POST.
	for _, a := range []string{"approve", "reject"} {
		if r := p.owner(t, http.MethodGet, "/request/t1/"+a, nil); r.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d, want 405", a, r.StatusCode)
		}
	}
	if got, _ := p.q.Get(ctx, "t1"); got.State != approval.StatePending {
		t.Fatal("a bad request changed the queue")
	}
}

func TestDecidedRequestShowsNoFormsAndCannotBeRedecided(t *testing.T) {
	p := newPage(t)
	_ = p.q.Submit(ctx, item("t1"))
	csrf := csrfFor(t, p, "t1")
	_ = p.q.Reject(ctx, "t1")

	r := p.owner(t, http.MethodGet, "/request/t1", nil)
	if strings.Contains(r.body, "<textarea") || strings.Contains(r.body, "/approve") || !strings.Contains(r.body, "rejected") {
		t.Fatalf("decided page still offers actions:\n%s", r.body)
	}
	if r := p.owner(t, http.MethodPost, "/request/t1/approve", url.Values{"text": {"x"}, "csrf": {csrf}}); r.StatusCode != http.StatusConflict {
		t.Fatalf("re-deciding = %d, want 409", r.StatusCode)
	}
	if got, _ := p.q.Get(ctx, "t1"); got.State != approval.StateRejected {
		t.Fatal("a decided request was changed")
	}
}

func (p *pageRig) watch(t *testing.T, method, path, authorization string) resp {
	t.Helper()
	req, err := http.NewRequest(method, p.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return resp{r, string(b)}
}

func TestTheWatchKeyListsQuestionsAndNothingElse(t *testing.T) {
	p := newPage(t)
	it := item("t1")
	it.DraftText = "the DRAFT says yes"
	if err := p.q.Submit(context.Background(), it); err != nil {
		t.Fatal(err)
	}
	key := "Bearer " + approval.WatchKey(ownerToken)

	r := p.watch(t, http.MethodGet, "/waiting.json", key)
	if r.StatusCode != http.StatusOK || !strings.Contains(r.body, `"id":"t1"`) || !strings.Contains(r.body, "Bob Colleague") {
		t.Fatalf("%d %s", r.StatusCode, r.body)
	}
	if strings.Contains(r.body, "DRAFT") {
		t.Fatalf("the draft is in the list: %s", r.body)
	}
	// It opens no draft and decides nothing, whichever way it is presented.
	for _, path := range []string{"/", "/request/t1", "/request/t1/approve", "/request/t1/reject", "/nope"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			if r := p.watch(t, method, path, key); r.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s %s with the watch key: %d", method, path, r.StatusCode)
			}
			if r := p.do(t, method, path, nil, "owner", approval.WatchKey(ownerToken)); r.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s %s with the watch key as password: %d", method, path, r.StatusCode)
			}
		}
	}
	if got, err := p.q.Get(context.Background(), "t1"); err != nil || got.State != approval.StatePending {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTheListNeedsTheWatchKey(t *testing.T) {
	p := newPage(t)
	for name, auth := range map[string]string{
		"nothing": "", "empty": "Bearer ", "wrong": "Bearer " + strings.Repeat("0", 64), "no scheme": approval.WatchKey(ownerToken),
		"another owner's": "Bearer " + approval.WatchKey(ownerToken+"x"), "the password itself": "Bearer " + ownerToken,
	} {
		if r := p.watch(t, http.MethodGet, "/waiting.json", auth); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, r.StatusCode)
		}
	}
	if r := p.watch(t, http.MethodPost, "/waiting.json", "Bearer "+approval.WatchKey(ownerToken)); r.StatusCode == http.StatusOK {
		t.Error("POST accepted")
	}
}
