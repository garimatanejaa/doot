package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"doot/internal/agent"
)

// TestLiveSmoke asks the real model one question against testdata/notes/status.
// It is skipped unless DOOT_LIVE_TEST=1 and the chosen provider's key are set, so
// the normal test run never calls the network. It never prints the key.
//
//	Anthropic: ANTHROPIC_API_KEY=... DOOT_LIVE_TEST=1 go test ./internal/agent -run TestLiveSmoke -v -count=1
//	Gemini:    GEMINI_API_KEY=... DOOT_MODEL_PROVIDER=gemini DOOT_LIVE_TEST=1 go test ./internal/agent -run TestLiveSmoke -v -count=1
//
// DOOT_MODEL can override the model name. The sample notes are public test data,
// which is why this is safe to run on Gemini's free tier.
func TestLiveSmoke(t *testing.T) {
	if os.Getenv("DOOT_LIVE_TEST") != "1" {
		t.Skip("set DOOT_LIVE_TEST=1 (and ANTHROPIC_API_KEY) to run the live smoke test")
	}
	provider, keyVar := agent.ProviderAnthropic, "ANTHROPIC_API_KEY"
	if os.Getenv("DOOT_MODEL_PROVIDER") == agent.ProviderGemini {
		provider, keyVar = agent.ProviderGemini, "GEMINI_API_KEY"
	}
	key := os.Getenv(keyVar)
	if key == "" {
		t.Skip(keyVar + " is not set")
	}
	folder, err := filepath.Abs(filepath.Join("..", "..", "testdata", "notes", "status"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(agent.Options{
		Provider:   provider,
		Model:      os.Getenv("DOOT_MODEL"),
		Topics:     map[string]string{"status": folder},
		APIKey:     key,
		MaxRetries: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	got, err := a.Answer(ctx, "status", "What is the status of the example project, and what was the last decision?")
	if err != nil {
		t.Fatalf("live answer failed: %v", err) // errors are sanitised: no key, no question
	}
	if got.Text == "" {
		t.Fatal("answer text is empty")
	}
	if len(got.Sources) == 0 {
		t.Fatalf("no sources; the model read no note. Text: %q", got.Text)
	}
	t.Logf("answer: %s", got.Text)
	for _, s := range got.Sources {
		t.Logf("source: %s (updated %s)", s.Path, s.UpdatedAt.Format(time.RFC3339))
	}
}
