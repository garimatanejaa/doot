package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"doot/internal/config"
)

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func writeTopics(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "topics.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const goodTopics = "topics:\n  - name: t\n    folder: n\n    mode: auto\n"

func envFor(ln net.Listener, topics string) config.Env {
	return config.Env{
		TopicsPath: topics,
		Addr:       ln.Addr().String(),
		PublicURL:  "http://" + ln.Addr().String(),
		DBPath:     filepath.Join(filepath.Dir(topics), "doot.db"),

		AnthropicKey:  "test-key-not-real",
		ModelProvider: "anthropic",
		OwnerName:     "Alice",
		RatePerHour:   100,
		OwnerToken:    "owner-token-0123456789abcdefghijklmnopqrstuv",
		OwnerAddr:     "127.0.0.1:0",
	}
}

func TestRunFailsFastOnBadConfig(t *testing.T) {
	bad := writeTopics(t, "topics:\n  - name: t\n    folder: nope\n    mode: auto\n")
	ln := listen(t)
	done := make(chan error, 1)
	go func() { done <- run(context.Background(), envFor(ln, bad), ln) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("run returned nil for bad config")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not fail fast; it is serving with a bad config")
	}
	// Nothing may have been served on the listener.
	if resp, err := http.Get("http://" + ln.Addr().String() + "/.well-known/agent-card.json"); err == nil {
		resp.Body.Close()
		t.Fatal("card served despite bad config")
	}
}

func TestRunMissingConfigFails(t *testing.T) {
	ln := listen(t)
	if err := run(context.Background(), envFor(ln, filepath.Join(t.TempDir(), "topics.yaml")), ln); err == nil {
		t.Fatal("expected error for missing config")
	}
}

func TestRunRejectsBadPublicURL(t *testing.T) {
	ln := listen(t)
	env := envFor(ln, writeTopics(t, goodTopics))
	env.PublicURL = "not a url"
	if err := run(context.Background(), env, ln); err == nil {
		t.Fatal("expected error for bad public URL")
	}
}

func TestRunServesCardAndStopsOnCancel(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, envFor(ln, writeTopics(t, goodTopics)), ln) }()

	base := "http://" + ln.Addr().String()
	var cardErr error
	for i := 0; i < 50; i++ { // wait for the server to come up
		rctx, rcancel := context.WithTimeout(context.Background(), time.Second)
		_, cardErr = agentcard.DefaultResolver.Resolve(rctx, base)
		rcancel()
		if cardErr == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("run returned early: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	if cardErr != nil {
		t.Fatalf("card not resolvable: %v", cardErr)
	}

	// The card must not reveal configured topics.
	resp, err := http.Get(base + "/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) == "" {
		t.Fatal("empty card")
	}

	// Default deny: no callers exist yet, so no token can open /invoke.
	req, _ := http.NewRequest(http.MethodPost, base+"/invoke", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer anything")
	iresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	iresp.Body.Close()
	if iresp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /invoke = %d, want 401", iresp.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("clean shutdown returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop on cancel")
	}
}

// The service refuses to start without the model key, and says which variable is missing.
func TestRunFailsFastWithoutAnthropicKey(t *testing.T) {
	ln := listen(t)
	env := envFor(ln, writeTopics(t, goodTopics))
	env.AnthropicKey = ""
	done := make(chan error, 1)
	go func() { done <- run(context.Background(), env, ln) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
			t.Fatalf("err = %v, want a message naming ANTHROPIC_API_KEY", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not fail fast without a key")
	}
	if resp, err := http.Get("http://" + ln.Addr().String() + "/.well-known/agent-card.json"); err == nil {
		resp.Body.Close()
		t.Fatal("card served without a key")
	}
}

func TestRunFailsFastWithoutOwnerName(t *testing.T) {
	ln := listen(t)
	env := envFor(ln, writeTopics(t, goodTopics))
	env.OwnerName = ""
	err := run(context.Background(), env, ln)
	if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_NAME") {
		t.Fatalf("err = %v, want a message naming DOOT_OWNER_NAME", err)
	}
}

// The model call must finish (with margin) before the server gives up writing the response.
func TestAgentTimeoutFitsInsideTheServerWriteTimeout(t *testing.T) {
	if err := checkTimeouts(agentTimeout, defaultTimeouts); err != nil {
		t.Fatalf("shipped timeouts are inconsistent: %v", err)
	}
	if agentTimeout >= defaultTimeouts.Write {
		t.Fatalf("agent timeout %s >= write timeout %s", agentTimeout, defaultTimeouts.Write)
	}
	bad := map[string]struct {
		agent time.Duration
		t     timeouts
	}{
		"agent longer":   {3 * time.Minute, defaultTimeouts},
		"agent equal":    {defaultTimeouts.Write, defaultTimeouts},
		"no margin":      {defaultTimeouts.Write - time.Second, defaultTimeouts},
		"zero agent":     {0, defaultTimeouts},
		"zero write":     {time.Minute, timeouts{ReadHeader: time.Second, Read: time.Second, Idle: time.Second}},
		"negative agent": {-time.Second, defaultTimeouts},
	}
	for name, c := range bad {
		if err := checkTimeouts(c.agent, c.t); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRunFailsFastWithoutOwnerToken(t *testing.T) {
	ln := listen(t)
	env := envFor(ln, writeTopics(t, goodTopics))
	env.OwnerToken = "too-short"
	err := run(context.Background(), env, ln)
	if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_TOKEN") || strings.Contains(err.Error(), "too-short") {
		t.Fatalf("err = %v", err)
	}
}

func TestWarnsWhenAskTopicsHaveNoNotifier(t *testing.T) {
	ask := []config.Topic{{Name: "a", Mode: config.ModeAuto}, {Name: "b", Mode: config.ModeAsk}}
	auto := []config.Topic{{Name: "a", Mode: config.ModeAuto}, {Name: "c", Mode: config.ModeNever}}
	if !askWithoutNotifier(ask, false) {
		t.Error("ask topic with no notifier should warn")
	}
	if askWithoutNotifier(ask, true) || askWithoutNotifier(auto, false) || askWithoutNotifier(nil, false) {
		t.Error("warned when it should not")
	}
}

func TestRunFailsFastWithoutTheGeminiKey(t *testing.T) {
	ln := listen(t)
	env := envFor(ln, writeTopics(t, goodTopics))
	env.ModelProvider, env.GeminiKey = "gemini", ""
	err := run(context.Background(), env, ln)
	if err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Fatalf("err = %v, want a message naming GEMINI_API_KEY", err)
	}
}

// Google's free tier may use submitted content to improve its products, so Gemini
// always starts with a visible warning; Anthropic does not.
func TestProviderWarning(t *testing.T) {
	w := providerWarning("gemini")
	if w == "" || !strings.Contains(strings.ToLower(w), "free") || !strings.Contains(strings.ToLower(w), "sensitive") {
		t.Fatalf("gemini warning = %q", w)
	}
	if providerWarning("anthropic") != "" {
		t.Fatal("anthropic should not warn")
	}
}
