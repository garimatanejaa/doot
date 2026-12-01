package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompleterSendsNoToolsAndReturnsText(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "m1", "type": "message", "role": "assistant", "model": "claude-sonnet-5-5",
			"content":     []map[string]any{{"type": "text", "text": "  summary text  "}},
			"stop_reason": "end_turn", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
	}))
	defer srv.Close()

	c, err := NewCompleter(Options{APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Complete(context.Background(), "SYSTEM RULES", "the input")
	if err != nil || out != "summary text" {
		t.Fatalf("%q %v", out, err)
	}
	if _, ok := got["tools"]; ok {
		t.Fatalf("tools sent: %v", got["tools"])
	}
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), "SYSTEM RULES") || !strings.Contains(string(b), "the input") {
		t.Fatalf("request = %s", b)
	}
}

func TestCompleterNeedsAKeyAndHidesErrors(t *testing.T) {
	if _, err := NewCompleter(Options{}); err == nil {
		t.Fatal("no key accepted")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"echo SECRET-INPUT"}}`, http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c, _ := NewCompleter(Options{APIKey: "k", BaseURL: srv.URL})
	_, err := c.Complete(context.Background(), "s", "SECRET-INPUT")
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "429") {
		t.Fatalf("err = %v", err)
	}
}
