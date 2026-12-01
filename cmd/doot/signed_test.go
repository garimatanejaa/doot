package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/config"
	"doot/internal/sigv1"
)

// Acceptance check for task 19, end to end: keygen, register the key, ask with
// a signed request; a replayed, stale or badly signed request is refused.
func TestSignedAskEndToEnd(t *testing.T) {
	base, _, _, statusDir := startDootNotes(t)
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "doot.key")

	var so, se bytes.Buffer
	if err := runAskCommand(context.Background(), []string{"keygen", "--out", keyFile}, askEnv(""), &so, &se); err != nil {
		t.Fatal(err)
	}
	pubLine := regexp.MustCompile(`public key: (\S+)`).FindStringSubmatch(so.String())
	if pubLine == nil || strings.Contains(so.String(), "PRIVATE KEY") {
		t.Fatalf("keygen output:\n%s", so.String())
	}
	if fi, _ := os.Stat(keyFile); fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %v", fi.Mode())
	}
	if err := runAskCommand(context.Background(), []string{"keygen", "--out", keyFile}, askEnv(""), &so, &se); err == nil {
		t.Fatal("keygen overwrote a key file")
	}

	// The owner registers the key. startDootNotes keeps its db next to topics.yaml.
	env := config.Env{DBPath: filepath.Join(filepath.Dir(statusDir), "doot.db")}
	so.Reset()
	if err := runCLI(context.Background(), []string{"caller", "add", "--name", "Sam", "--topics", "status", "--public-key", pubLine[1]}, env, &so, &se); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(so.String(), "token:") {
		t.Fatalf("a token was issued for a key caller:\n%s", so.String())
	}
	callerID := regexp.MustCompile(`caller added: (c_[0-9a-f]{16})`).FindStringSubmatch(so.String())[1]

	keyEnv := func(k string) string {
		switch k {
		case askKeyFileEnv:
			return keyFile
		case askCallerEnv:
			return callerID
		}
		return ""
	}
	so.Reset()
	if err := runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "status", "How is it?"}, keyEnv, &so, &se); err != nil {
		t.Fatalf("%v\n%s", err, so.String())
	}
	if !strings.Contains(so.String(), "The project is on track.") {
		t.Fatalf("signed ask:\n%s", so.String())
	}

	// Raw signed requests against the real store.
	priv, err := loadPrivateKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"GetExtendedAgentCard","params":{}}`
	mk := func(k ed25519.PrivateKey, at time.Time) *http.Request {
		req, _ := http.NewRequest(http.MethodPost, base+"/invoke", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("A2A-Version", string(a2a.Version))
		if err := sigv1.Sign(req, callerID, k, at); err != nil {
			t.Fatal(err)
		}
		return req
	}
	send := func(req *http.Request) int {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	first := mk(priv, time.Now())
	again := first.Clone(context.Background())
	if code := send(first); code != http.StatusOK {
		t.Fatalf("signed card = %d", code)
	}
	again.Body, _ = first.GetBody()
	if code := send(again); code != http.StatusUnauthorized {
		t.Errorf("replay = %d, want 401", code)
	}
	if code := send(mk(priv, time.Now().Add(-6*time.Minute))); code != http.StatusUnauthorized {
		t.Errorf("stale = %d, want 401", code)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if code := send(mk(other, time.Now())); code != http.StatusUnauthorized {
		t.Errorf("bad signature = %d, want 401", code)
	}

	// A group-readable key file is refused.
	if err := os.Chmod(keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "status", "q"}, keyEnv, &so, &se); err == nil ||
		!strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("err = %v", err)
	}
}
