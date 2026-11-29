package a2aserver_test

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"doot/internal/a2aserver"
	"doot/internal/store"
)

const (
	knownToken = "tok-known-0123456789abcdefghijklmnop"
	knownID    = "caller-1"
)

// fakeCallers is an in-memory CallerLookup that records what it was asked.
type fakeCallers struct {
	mu     sync.Mutex
	byHash map[string]store.Caller
	asked  []string // every hash looked up
	err    error    // returned instead of a lookup result, to simulate a store failure
}

func newFakeCallers() *fakeCallers {
	f := &fakeCallers{byHash: map[string]store.Caller{}}
	f.add(knownID, "Colleague", knownToken)
	return f
}

func (f *fakeCallers) add(id, name, token string) {
	c := store.Caller{ID: id, Name: name, TokenHash: store.HashToken(token)}
	f.byHash[c.TokenHash] = c
}

// revoke marks the caller holding token as revoked.
func (f *fakeCallers) revoke(token string) {
	h := store.HashToken(token)
	c := f.byHash[h]
	now := time.Now()
	c.RevokedAt = &now
	f.byHash[h] = c
}

func (f *fakeCallers) CallerByTokenHash(_ context.Context, hash string) (store.Caller, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, hash)
	if f.err != nil {
		return store.Caller{}, f.err
	}
	c, ok := f.byHash[hash]
	if !ok {
		return store.Caller{}, store.ErrNotFound
	}
	return c, nil
}

func (f *fakeCallers) lookups() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

var errBoom = errors.New("boom")

// recorder is an executor that records that it ran and who the caller was.
type recorder struct {
	mu    sync.Mutex
	calls int
	users []*a2asrv.User
}

func (r *recorder) executor() a2asrv.AgentExecutor {
	return a2asrv.AgentExecutorFunc(func(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		r.mu.Lock()
		r.calls++
		r.users = append(r.users, ec.User)
		r.mu.Unlock()
		return func(yield func(a2a.Event, error) bool) {
			if ec.StoredTask == nil {
				if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
			}
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateRejected, nil), nil)
		}
	})
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func testOptions(publicURL string, callers a2aserver.CallerLookup) a2aserver.Options {
	return a2aserver.Options{
		Name:        "Doot (test owner)",
		Description: "Answers questions from the owner's shared notes.",
		Version:     "0.0.1",
		PublicURL:   publicURL,
		Callers:     callers,
		OwnerName:   "Alice",
		Audit:       newMemAudit(),
	}
}

// startWith serves a handler built from opts, whose public URL is the test server's address.
func startWith(opts func(publicURL string) a2aserver.Options) (*httptest.Server, error) {
	srv := httptest.NewUnstartedServer(nil)
	h, err := a2aserver.New(opts("http://" + srv.Listener.Addr().String()))
	if err != nil {
		srv.Close()
		return nil, err
	}
	srv.Config.Handler = h
	srv.Start()
	return srv, nil
}

type headerRT struct {
	header string
	base   http.RoundTripper
}

func (h headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if h.header != "" {
		r.Header.Set("Authorization", h.header)
	}
	return h.base.RoundTrip(r)
}

// authedClient sends "Authorization: Bearer <token>" on every request.
func authedClient(srv *httptest.Server, token string) *http.Client {
	return &http.Client{Transport: headerRT{header: "Bearer " + token, base: srv.Client().Transport}}
}
