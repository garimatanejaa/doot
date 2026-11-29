package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"doot/internal/agent"
)

// The stand-in model must drive the real agent loop end to end: list the notes, read one, answer.
func TestStandInModelAnswersFromTheSampleNotes(t *testing.T) {
	srv := httptest.NewServer(handler())
	defer srv.Close()

	folder, err := filepath.Abs(filepath.Join("..", "..", "..", "testdata", "notes", "status"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(agent.Options{
		Provider: agent.ProviderAnthropic,
		Topics:   map[string]string{"project-status": folder},
		APIKey:   "not-a-real-key",
		BaseURL:  srv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Answer(context.Background(), "project-status", "How is the project going?")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sources) != 1 || got.Sources[0].Path != "example.md" {
		t.Fatalf("sources = %+v", got.Sources)
	}
	// It says plainly that it is a stand-in, and quotes the note so the reader can see a real read happened.
	if !strings.Contains(got.Text, "stand-in") || !strings.Contains(got.Text, "example.md") {
		t.Fatalf("text = %q", got.Text)
	}
	if !strings.Contains(got.Text, "read-only notes folder") {
		t.Fatalf("answer does not quote the note: %q", got.Text)
	}
}

func TestStandInModelHandlesAnEmptyFolder(t *testing.T) {
	srv := httptest.NewServer(handler())
	defer srv.Close()
	a, err := agent.New(agent.Options{
		Provider: agent.ProviderAnthropic, Topics: map[string]string{"empty": t.TempDir()},
		APIKey: "x", BaseURL: srv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Answer(context.Background(), "empty", "anything?")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != agent.NotFoundText {
		t.Fatalf("an empty folder must end in the standard no-answer text, got %q", got.Text)
	}
}

func TestOnlyTheMessagesEndpoint(t *testing.T) {
	srv := httptest.NewServer(handler())
	defer srv.Close()
	for method, path := range map[string]string{"GET": "/v1/messages", "POST": "/other", "PUT": "/v1/messages"} {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader("{}"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s %s answered 200", method, path)
		}
	}
	// Garbage in must not crash it.
	resp, err := http.Post(srv.URL+"/v1/messages", "application/json", strings.NewReader("not json"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad body = %d %s", resp.StatusCode, b)
	}
	var v any
	_ = json.Unmarshal(b, &v)
}

// A stand-in for a model must never be reachable from outside the machine.
func TestRefusesToListenBeyondLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:9100", ":9100", "[::]:9100", "10.0.0.5:9100", "example.com:9100"} {
		if err := checkLoopback(addr); err == nil {
			t.Errorf("%q accepted", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:9100", "[::1]:9100", "localhost:9100"} {
		if err := checkLoopback(addr); err != nil {
			t.Errorf("%q refused: %v", addr, err)
		}
	}
}
