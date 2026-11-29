package a2aserver_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"doot/internal/a2aserver"
	"doot/internal/store"
)

// jsonrpcSend is a minimal A2A SendMessage call, posted raw so auth can be tested without a client.
const jsonrpcSend = `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}]}}}`

// lockedBuf is a bytes.Buffer safe for concurrent log writes.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type rig struct {
	srv     *httptest.Server
	callers *fakeCallers
	rec     *recorder
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{callers: newFakeCallers(), rec: &recorder{}}
	srv, err := startWith(func(u string) a2aserver.Options {
		o := testOptions(u, r.callers)
		o.Executor = r.rec.executor()
		return o
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	r.srv = srv
	return r
}

func (r *rig) post(t *testing.T, authz string, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, r.srv.URL+path, strings.NewReader(jsonrpcSend))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", string(a2a.Version))
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	resp, err := r.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// Unknown callers: 401, a Bearer challenge, no body detail, and the executor never runs.
func TestUnauthenticatedCallsAreRefused(t *testing.T) {
	long := strings.Repeat("a", 5000)
	cases := map[string]string{
		"no header":        "",
		"empty bearer":     "Bearer ",
		"bearer no space":  "Bearer",
		"wrong token":      "Bearer not-a-real-token",
		"wrong scheme":     "Basic " + knownToken,
		"token alone":      knownToken,
		"extra parts":      "Bearer " + knownToken + " extra",
		"tab in token":     "Bearer tok\ten",
		"token with space": "Bearer tok en",
		"overlong token":   "Bearer " + long,
		"token prefix":     "Bearer " + knownToken[:10],
		"token plus junk":  "Bearer " + knownToken + "x",
	}
	for name, authz := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			resp := r.post(t, authz, "/invoke")
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", resp.StatusCode)
			}
			if !strings.EqualFold(strings.Fields(resp.Header.Get("WWW-Authenticate"))[0], "Bearer") {
				t.Fatalf("WWW-Authenticate = %q", resp.Header.Get("WWW-Authenticate"))
			}
			var b bytes.Buffer
			_, _ = b.ReadFrom(resp.Body)
			if strings.Contains(b.String(), knownToken) || strings.Contains(b.String(), knownID) {
				t.Fatalf("body leaks: %q", b.String())
			}
			if r.rec.count() != 0 {
				t.Fatal("executor ran for an unauthenticated call")
			}
			for _, h := range r.callers.lookups() {
				if len(h) > 100 {
					t.Fatalf("store was asked about an overlong credential (%d chars)", len(h))
				}
			}
		})
	}
}

func TestTokenInQueryOrBodyIsIgnored(t *testing.T) {
	r := newRig(t)
	resp := r.post(t, "", "/invoke?access_token="+knownToken)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	if r.rec.count() != 0 {
		t.Fatal("executor ran")
	}
}

func TestRevokedCallerIsRefused(t *testing.T) {
	r := newRig(t)
	r.callers.revoke(knownToken)
	resp := r.post(t, "Bearer "+knownToken, "/invoke")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	if r.rec.count() != 0 {
		t.Fatal("executor ran for a revoked caller")
	}
}

// Revoked and unknown must look the same from outside.
func TestRevokedAndUnknownAreIndistinguishable(t *testing.T) {
	r := newRig(t)
	r.callers.revoke(knownToken)
	a := r.post(t, "Bearer "+knownToken, "/invoke")
	b := r.post(t, "Bearer nobody", "/invoke")
	var ba, bb bytes.Buffer
	_, _ = ba.ReadFrom(a.Body)
	_, _ = bb.ReadFrom(b.Body)
	if a.StatusCode != b.StatusCode || ba.String() != bb.String() ||
		a.Header.Get("WWW-Authenticate") != b.Header.Get("WWW-Authenticate") {
		t.Fatalf("distinguishable: %d %q vs %d %q", a.StatusCode, ba.String(), b.StatusCode, bb.String())
	}
}

// A broken store must deny, never allow.
func TestStoreFailureDenies(t *testing.T) {
	r := newRig(t)
	r.callers.err = errBoom
	resp := r.post(t, "Bearer "+knownToken, "/invoke")
	if resp.StatusCode == http.StatusOK {
		t.Fatal("request allowed while the store was failing")
	}
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	if strings.Contains(b.String(), "boom") {
		t.Fatalf("store error leaks: %q", b.String())
	}
	if r.rec.count() != 0 {
		t.Fatal("executor ran")
	}
}

// Rule 6: only the hash reaches the store, and the raw token never reaches logs.
func TestStoreSeesOnlyHashAndLogsHaveNoToken(t *testing.T) {
	logs := &lockedBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	r := newRig(t)
	const secret = "SECRET-WRONG-TOKEN-987654321"
	r.post(t, "Bearer "+secret, "/invoke")
	r.post(t, "Bearer "+knownToken, "/invoke")

	asked := r.callers.lookups()
	if len(asked) != 2 {
		t.Fatalf("lookups = %v", asked)
	}
	if asked[0] != store.HashToken(secret) || asked[1] != store.HashToken(knownToken) {
		t.Fatalf("store was asked %v", asked)
	}
	for _, h := range asked {
		if h == secret || h == knownToken {
			t.Fatal("raw token reached the store")
		}
	}
	r.srv.Close() // let server goroutines finish logging before reading
	for _, bad := range []string{secret, knownToken, "Bearer "} {
		if strings.Contains(logs.String(), bad) {
			t.Fatalf("logs contain %q:\n%s", bad, logs.String())
		}
	}
}

// Known callers reach the executor, and it learns who they are.
func TestKnownCallerCanSendATask(t *testing.T) {
	r := newRig(t)
	card, err := agentcard.DefaultResolver.Resolve(ctx(t), r.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := a2aclient.NewFromCard(ctx(t), card, a2aclient.WithJSONRPCTransport(authedClient(r.srv, knownToken)))
	if err != nil {
		t.Fatal(err)
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("What is the project status?"))
	if _, err := client.SendMessage(ctx(t), &a2a.SendMessageRequest{Message: msg}); err != nil {
		t.Fatalf("known caller refused: %v", err)
	}
	if r.rec.count() != 1 {
		t.Fatalf("executor ran %d times, want 1", r.rec.count())
	}
	u := r.rec.users[0]
	if u == nil || !u.Authenticated || u.Name != knownID {
		t.Fatalf("executor saw user %+v, want authenticated %q", u, knownID)
	}
}

func TestBearerSchemeIsCaseInsensitive(t *testing.T) {
	r := newRig(t)
	resp := r.post(t, "bearer "+knownToken, "/invoke")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if r.rec.count() != 1 {
		t.Fatal("executor did not run")
	}
}

// Unknown callers still see the card, with no skills; a bad token does not hide it.
func TestCardStaysPublic(t *testing.T) {
	r := newRig(t)
	for _, authz := range []string{"", "Bearer wrong", "Bearer " + knownToken} {
		req, _ := http.NewRequest(http.MethodGet, r.srv.URL+"/.well-known/agent-card.json", nil)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		resp, err := r.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("card with %q = %d", authz, resp.StatusCode)
		}
	}
	card, err := agentcard.DefaultResolver.Resolve(context.Background(), r.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Skills) != 0 {
		t.Fatalf("skills = %+v", card.Skills)
	}
}

func TestNewRequiresCallerLookup(t *testing.T) {
	o := testOptions("http://127.0.0.1:1", nil)
	if _, err := a2aserver.New(o); err == nil {
		t.Fatal("New accepted nil Callers; it must fail closed")
	}
}
