package a2aserver_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"doot/internal/a2aserver"
	"doot/internal/sigv1"
	"doot/internal/store"
)

const keyCallerID = "c_00000000000000aa"

// signedCallers adds key callers and a nonce store to fakeCallers.
type signedCallers struct {
	*fakeCallers
	mu     sync.Mutex
	byID   map[string]store.Caller
	nonces map[string]bool
}

func (s *signedCallers) CallerByID(_ context.Context, id string) (store.Caller, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.byID[id]
	if !ok {
		return store.Caller{}, store.ErrNotFound
	}
	return c, nil
}

func (s *signedCallers) UseNonce(_ context.Context, callerID, nonce string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := callerID + "/" + nonce
	if s.nonces[k] {
		return store.ErrReplay
	}
	s.nonces[k] = true
	return nil
}

type signedRig struct {
	*rig
	priv    ed25519.PrivateKey
	callers *signedCallers
}

func newSignedRig(t *testing.T) *signedRig {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sc := &signedCallers{fakeCallers: newFakeCallers(), byID: map[string]store.Caller{
		keyCallerID: {ID: keyCallerID, Name: "Sam", PublicKey: sigv1.EncodePublicKey(pub)},
	}, nonces: map[string]bool{}}
	r := &rig{callers: sc.fakeCallers, rec: &recorder{}}
	srv, err := startWith(func(u string) a2aserver.Options {
		o := testOptions(u, sc)
		o.Executor = r.rec.executor()
		return o
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	r.srv = srv
	return &signedRig{rig: r, priv: priv, callers: sc}
}

func (s *signedRig) request(t *testing.T, priv ed25519.PrivateKey, at time.Time) *http.Request {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, s.srv.URL+"/invoke", strings.NewReader(jsonrpcSend))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", string(a2a.Version))
	if err := sigv1.Sign(req, keyCallerID, priv, at); err != nil {
		t.Fatal(err)
	}
	return req
}

func (s *signedRig) do(t *testing.T, req *http.Request) int {
	t.Helper()
	resp, err := s.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// Acceptance check for task 19.
func TestSignedRequests(t *testing.T) {
	s := newSignedRig(t)

	// A good signed request is accepted as the key's caller.
	good := s.request(t, s.priv, time.Now())
	replay := good.Clone(context.Background())
	if code := s.do(t, good); code != http.StatusOK {
		t.Fatalf("signed request = %d", code)
	}
	if u := s.rec.lastUser(); u == nil || u.Name != keyCallerID {
		t.Fatalf("caller = %+v", u)
	}

	// The same request again (same nonce) is a replay.
	body, _ := good.GetBody()
	replay.Body = body
	if code := s.do(t, replay); code != http.StatusUnauthorized {
		t.Fatalf("replay = %d", code)
	}

	// Stale and future timestamps.
	for name, at := range map[string]time.Time{"stale": time.Now().Add(-10 * time.Minute), "future": time.Now().Add(10 * time.Minute)} {
		if code := s.do(t, s.request(t, s.priv, at)); code != http.StatusUnauthorized {
			t.Errorf("%s = %d", name, code)
		}
	}

	// A signature from another key, or over a changed body.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if code := s.do(t, s.request(t, other, time.Now())); code != http.StatusUnauthorized {
		t.Errorf("other key = %d", code)
	}
	tampered := s.request(t, s.priv, time.Now())
	tampered.Body = nopBody(strings.Replace(jsonrpcSend, "hi", "ho", 1))
	tampered.ContentLength = -1
	if code := s.do(t, tampered); code != http.StatusUnauthorized {
		t.Errorf("tampered body = %d", code)
	}

	// Unknown, revoked or keyless callers.
	for name, mut := range map[string]func(sc *signedCallers){
		"unknown": func(sc *signedCallers) { delete(sc.byID, keyCallerID) },
		"revoked": func(sc *signedCallers) {
			c := sc.byID[keyCallerID]
			now := time.Now()
			c.RevokedAt = &now
			sc.byID[keyCallerID] = c
		},
		"no key": func(sc *signedCallers) {
			c := sc.byID[keyCallerID]
			c.PublicKey = ""
			sc.byID[keyCallerID] = c
		},
	} {
		s2 := newSignedRig(t)
		mut(s2.callers)
		if code := s2.do(t, s2.request(t, s2.priv, time.Now())); code != http.StatusUnauthorized {
			t.Errorf("%s = %d", name, code)
		}
		if s2.rec.count() != 0 {
			t.Errorf("%s: executor ran", name)
		}
	}

	// Malformed headers.
	bad := s.request(t, s.priv, time.Now())
	bad.Header.Set(sigv1.HeaderTimestamp, strconv.Itoa(-1))
	if code := s.do(t, bad); code != http.StatusUnauthorized {
		t.Errorf("malformed = %d", code)
	}
}

// A store that cannot record nonces does not get signed requests.
func TestSignedRequestsNeedANonceStore(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	r := newRig(t) // fakeCallers only: no CallerByID or UseNonce
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/invoke", strings.NewReader(jsonrpcSend))
	if err := sigv1.Sign(req, keyCallerID, priv, time.Now()); err != nil {
		t.Fatal(err)
	}
	resp, err := r.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func nopBody(s string) io.ReadCloser { return io.NopCloser(strings.NewReader(s)) }

func (r *recorder) lastUser() *a2asrv.User {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.users) == 0 {
		return nil
	}
	return r.users[len(r.users)-1]
}

func TestSignedRequestBindsTheQueryString(t *testing.T) {
	s := newSignedRig(t)
	req := s.request(t, s.priv, time.Now())
	req.URL.RawQuery = "x=1"
	if err := sigv1.Sign(req, keyCallerID, s.priv, time.Now()); err != nil {
		t.Fatal(err)
	}
	changed := req.Clone(context.Background())
	changed.URL.RawQuery = "x=2"
	body, _ := req.GetBody()
	changed.Body = body
	if code := s.do(t, changed); code != http.StatusUnauthorized {
		t.Fatalf("changed query = %d", code)
	}
}
