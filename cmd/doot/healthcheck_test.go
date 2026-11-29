package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"doot/internal/config"
)

// healthEnv points the check at addr.
func healthEnv(addr string) config.Env {
	return config.Env{Addr: addr, PublicURL: "https://doot.example.com"}
}

func TestHealthcheckPassesWhenTheCardIsServed(t *testing.T) {
	var path atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.Method + " " + r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"Doot"}`))
	}))
	defer srv.Close()

	c := cliEnv{env: healthEnv(strings.TrimPrefix(srv.URL, "http://"))}
	out, _, err := c.do(t, "healthcheck")
	if err != nil {
		t.Fatalf("healthy server failed the check: %v", err)
	}
	if got := path.Load(); got != "GET /.well-known/agent-card.json" {
		t.Fatalf("checked %v, want the public card", got)
	}
	if strings.TrimSpace(out) != "ok" {
		t.Fatalf("output = %q", out)
	}
}

func TestHealthcheckFails(t *testing.T) {
	status := func(code int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
		t.Cleanup(srv.Close)
		return strings.TrimPrefix(srv.URL, "http://")
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusFound)
	}))
	defer redirect.Close()
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	closedAddr := closed.Addr().String()
	_ = closed.Close()

	for name, addr := range map[string]string{
		"server error":  status(500),
		"not found":     status(404),
		"unauthorized":  status(401),
		"redirect":      strings.TrimPrefix(redirect.URL, "http://"),
		"nothing there": closedAddr,
	} {
		c := cliEnv{env: healthEnv(addr)}
		out, _, err := c.do(t, "healthcheck")
		if err == nil {
			t.Errorf("%s: passed, output %q", name, out)
		}
	}
}

// A hung server must not hang the check: Docker would stack up stuck probes.
func TestHealthcheckIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(30 * time.Second):
		}
	}))
	defer srv.Close()
	c := cliEnv{env: healthEnv(strings.TrimPrefix(srv.URL, "http://"))}
	start := time.Now()
	if _, _, err := c.do(t, "healthcheck"); err == nil {
		t.Fatal("a hung server passed")
	}
	if time.Since(start) > 8*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
}

// Inside a container the service listens on 0.0.0.0 or all interfaces; the check must dial locally.
func TestHealthcheckDialsLocalForWildcardAddresses(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("{}")) })}
	go srv.Serve(ln)
	defer srv.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	for _, addr := range []string{"0.0.0.0:" + port, ":" + port, "[::]:" + port} {
		c := cliEnv{env: healthEnv(addr)}
		if _, _, err := c.do(t, "healthcheck"); err != nil {
			t.Errorf("addr %q: %v", addr, err)
		}
	}
}

func TestHealthcheckRejectsExtraArguments(t *testing.T) {
	c := cliEnv{env: healthEnv("127.0.0.1:1")}
	if _, _, err := c.do(t, "healthcheck", "stray"); err == nil {
		t.Fatal("accepted a stray argument")
	}
}
