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
// It is skipped unless DOOT_LIVE_TEST=1 and ANTHROPIC_API_KEY are both set, so
// the normal test run never calls the network. It never prints the key.
//
//	DOOT_LIVE_TEST=1 go test ./internal/agent -run TestLiveSmoke -v -count=1
func TestLiveSmoke(t *testing.T) {
	if os.Getenv("DOOT_LIVE_TEST") != "1" {
		t.Skip("set DOOT_LIVE_TEST=1 (and ANTHROPIC_API_KEY) to run the live smoke test")
	}
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		t.Skip("ANTHROPIC_API_KEY is not set")
	}
	folder, err := filepath.Abs(filepath.Join("..", "..", "testdata", "notes", "status"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(agent.Options{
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
