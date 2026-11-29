package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/a2aserver"
	"doot/internal/config"
	"doot/internal/store"
)

type cliEnv struct {
	env config.Env
}

func newCLIEnv(t *testing.T) cliEnv {
	t.Helper()
	return cliEnv{env: config.Env{DBPath: filepath.Join(t.TempDir(), "doot.db")}}
}

// do runs the CLI and returns stdout, stderr and the error.
func (c cliEnv) do(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	err := runCLI(context.Background(), args, c.env, &out, &errb)
	return out.String(), errb.String(), err
}

func tokenFrom(t *testing.T, out string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if tok, ok := strings.CutPrefix(l, "token: "); ok {
			return strings.TrimSpace(tok)
		}
	}
	t.Fatalf("no token line in output:\n%s", out)
	return ""
}

func (c cliEnv) store(t *testing.T) *store.SQLite {
	t.Helper()
	s, err := store.Open(context.Background(), c.env.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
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

func TestCallerAddListRevoke(t *testing.T) {
	var logs lockedBuf
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	c := newCLIEnv(t)
	out, errOut, err := c.do(t, "caller", "add", "--name", "Alice", "--topics", "status,decisions")
	if err != nil {
		t.Fatal(err)
	}
	tok := tokenFrom(t, out)
	if len(tok) != 43 {
		t.Fatalf("token length = %d, want 43 (32 bytes base64url)", len(tok))
	}
	if strings.Count(out, tok) != 1 {
		t.Fatalf("token must be printed exactly once:\n%s", out)
	}
	if strings.Contains(errOut, tok) {
		t.Fatal("token on stderr")
	}

	// Stored by hash only; topics saved.
	got, err := c.store(t).CallerByTokenHash(context.Background(), store.HashToken(tok))
	if err != nil || got.Name != "Alice" || strings.Join(got.Topics, ",") != "decisions,status" {
		t.Fatalf("stored caller = %+v, %v", got, err)
	}

	// list: shows who, never a secret.
	list, _, err := c.do(t, "caller", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{got.ID, "Alice", "decisions", "status", "active"} {
		if !strings.Contains(list, want) {
			t.Errorf("list missing %q:\n%s", want, list)
		}
	}
	for _, bad := range []string{tok, store.HashToken(tok)} {
		if strings.Contains(list, bad) {
			t.Errorf("list leaks secret %q", bad)
		}
	}

	// revoke
	if _, _, err := c.do(t, "caller", "revoke", got.ID); err != nil {
		t.Fatal(err)
	}
	list, _, _ = c.do(t, "caller", "list")
	if !strings.Contains(list, "revoked") || strings.Contains(list, "active") {
		t.Fatalf("list after revoke:\n%s", list)
	}
	if _, _, err := c.do(t, "caller", "revoke", got.ID); err != nil { // idempotent
		t.Fatalf("second revoke: %v", err)
	}
	if _, _, err := c.do(t, "caller", "revoke", "no-such-id"); err == nil {
		t.Fatal("revoking an unknown id succeeded")
	}

	// Rule 6: the token never reached the logs.
	if strings.Contains(logs.String(), tok) {
		t.Fatalf("token in logs:\n%s", logs.String())
	}
}

func TestCallerAddRejectsBadInput(t *testing.T) {
	cases := map[string][]string{
		"no name":         {"caller", "add", "--topics", "a"},
		"blank name":      {"caller", "add", "--name", "  ", "--topics", "a"},
		"no topics":       {"caller", "add", "--name", "A"},
		"empty topics":    {"caller", "add", "--name", "A", "--topics", ""},
		"empty topic":     {"caller", "add", "--name", "A", "--topics", "a,,b"},
		"bad topic case":  {"caller", "add", "--name", "A", "--topics", "Status"},
		"bad topic slash": {"caller", "add", "--name", "A", "--topics", "../x"},
		"unknown flag":    {"caller", "add", "--name", "A", "--topics", "a", "--admin"},
		"extra arg":       {"caller", "add", "--name", "A", "--topics", "a", "stray"},
		"revoke no id":    {"caller", "revoke"},
		"revoke extra":    {"caller", "revoke", "a", "b"},
		"unknown sub":     {"caller", "delete", "x"},
		"no sub":          {"caller"},
		"unknown command": {"frobnicate"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			c := newCLIEnv(t)
			out, _, err := c.do(t, args...)
			if err == nil {
				t.Fatalf("expected error, output:\n%s", out)
			}
			if strings.Contains(out, "token: ") {
				t.Fatal("a token was printed for a rejected command")
			}
			list, _, _ := c.do(t, "caller", "list")
			if strings.Contains(list, "active") {
				t.Fatalf("rejected command created a caller:\n%s", list)
			}
		})
	}
}

// The store-backed lookup plugs into the server: a CLI-made token opens /invoke, a revoked one does not.
func TestCLITokenAuthenticatesAgainstServer(t *testing.T) {
	c := newCLIEnv(t)
	out, _, err := c.do(t, "caller", "add", "--name", "Alice", "--topics", "status")
	if err != nil {
		t.Fatal(err)
	}
	tok := tokenFrom(t, out)
	s := c.store(t)

	srv := httptest.NewUnstartedServer(nil)
	h, err := a2aserver.New(a2aserver.Options{
		Name: "n", Description: "d", Version: "1", OwnerName: "Alice",
		PublicURL: "http://" + srv.Listener.Addr().String(),
		Callers:   s, // *store.SQLite must satisfy a2aserver.CallerLookup
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = h
	srv.Start()
	defer srv.Close()

	status := func(token string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/invoke", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{}}`))
		req.Header.Set("A2A-Version", string(a2a.Version))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := status(tok); got == http.StatusUnauthorized {
		t.Fatal("valid CLI token was refused")
	}
	if got := status("some-other-token"); got != http.StatusUnauthorized {
		t.Fatalf("unknown token = %d, want 401", got)
	}

	callers, _ := s.ListCallers(context.Background())
	if _, _, err := c.do(t, "caller", "revoke", callers[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := status(tok); got != http.StatusUnauthorized {
		t.Fatalf("revoked token = %d, want 401", got)
	}
}

// An unknown id must not be echoed back: someone may have pasted a token by mistake.
func TestRevokeUnknownIDDoesNotEchoArgument(t *testing.T) {
	c := newCLIEnv(t)
	const arg = "PASTED-TOKEN-ABC123xyz"
	out, errOut, err := c.do(t, "caller", "revoke", arg)
	if err == nil {
		t.Fatal("expected an error for an unknown id")
	}
	if !strings.Contains(err.Error(), "no caller") {
		t.Fatalf("error should say no caller was found, got %q", err)
	}
	for name, text := range map[string]string{"error": err.Error(), "stdout": out, "stderr": errOut} {
		if strings.Contains(text, arg) {
			t.Fatalf("%s echoes the argument: %q", name, text)
		}
	}
}
