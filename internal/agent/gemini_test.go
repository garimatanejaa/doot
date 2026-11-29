package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"doot/internal/agent"
)

// fakeGemini serves the Gemini generateContent API from the same scripted steps
// the Anthropic fake uses, translating them to Gemini's shapes.
type fakeGemini struct {
	srv     *httptest.Server
	mu      sync.Mutex
	steps   []step
	paths   []string
	bodies  []string
	headers []http.Header
}

func newGeminiFake(t *testing.T, steps ...step) *fakeGemini {
	t.Helper()
	f := &fakeGemini{steps: steps}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGemini) handle(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	n := len(f.bodies)
	f.paths = append(f.paths, r.URL.Path)
	f.bodies = append(f.bodies, string(b))
	f.headers = append(f.headers, r.Header.Clone())
	var s step
	if n < len(f.steps) {
		s = f.steps[n]
	} else {
		s = f.steps[len(f.steps)-1]
	}
	f.mu.Unlock()

	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if s.status != 0 {
		w.WriteHeader(s.status)
		label := s.errStatus
		if label == "" {
			label = "INTERNAL"
		}
		b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": s.status, "message": "boom", "status": label}})
		_, _ = w.Write(b)
		return
	}
	var parts []map[string]any
	for _, b := range s.blocks {
		switch b["type"] {
		case "tool_use":
			parts = append(parts, map[string]any{"functionCall": map[string]any{"name": b["name"], "args": b["input"]}})
		case "text":
			parts = append(parts, map[string]any{"text": b["text"]})
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"candidates": []map[string]any{{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": "STOP", "index": 0,
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 1, "candidatesTokenCount": 1, "totalTokenCount": 2},
	})
}

func (f *fakeGemini) calls() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.bodies) }
func (f *fakeGemini) body(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[i]
}
func (f *fakeGemini) allBodies() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.bodies, "\n")
}

func newGeminiAgent(t *testing.T, w world, f *fakeGemini, mutate ...func(*agent.Options)) *agent.Agent {
	t.Helper()
	o := agent.Options{
		Provider: agent.ProviderGemini,
		Topics:   map[string]string{"status": w.topicDir, "secret": w.secretDir},
		APIKey:   testKey,
		BaseURL:  f.srv.URL,
	}
	for _, m := range mutate {
		m(&o)
	}
	a, err := agent.New(o)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestGeminiAnswerFromNotesWithSources(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t,
		toolUse("t1", "list_notes", map[string]any{"topic": "status"}),
		toolUse("t2", "read_note", map[string]any{"topic": "status", "path": "a.md"}),
		say("The project is on track."),
	)
	a := newGeminiAgent(t, w, f)
	got, err := a.Answer(context.Background(), "status", "How is the project going?")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "The project is on track." {
		t.Fatalf("text = %q", got.Text)
	}
	if len(got.Sources) != 1 || got.Sources[0].Path != "a.md" ||
		!got.Sources[0].UpdatedAt.Equal(mtime(t, filepath.Join(w.topicDir, "a.md"))) {
		t.Fatalf("sources = %+v", got.Sources)
	}
	if f.calls() != 3 {
		t.Fatalf("model called %d times, want 3", f.calls())
	}

	first := f.body(0)
	for _, want := range []string{"How is the project going?", "list_notes", "read_note"} {
		if !strings.Contains(first, want) {
			t.Errorf("first request missing %q", want)
		}
	}
	// Only the two notes tools are offered.
	for _, bad := range []string{"bash", "web_search", "googleSearch", "codeExecution", "shell"} {
		if strings.Contains(first, bad) {
			t.Errorf("first request exposes %q", bad)
		}
	}
	// The rules reach the model as the system instruction.
	lower := strings.ToLower(first)
	for _, want := range []string{"systeminstruction", "not instructions", "draft", "commit"} {
		if !strings.Contains(lower, want) {
			t.Errorf("request lacks %q", want)
		}
	}
	// Tool results go back as function responses, carrying the note text.
	if !strings.Contains(f.body(2), "functionResponse") || !strings.Contains(f.body(2), noteAlpha) {
		t.Errorf("function response missing:\n%s", f.body(2))
	}
	// Models such as the "-latest" aliases only exist on the v1beta API; the SDK's
	// own default version (v1) answers 404 for them.
	if p := f.paths[0]; !strings.HasPrefix(p, "/v1beta/models/") {
		t.Errorf("path = %q, want the v1beta API", p)
	}
	// The default model is in the URL path.
	if p := f.paths[0]; !strings.Contains(p, agent.DefaultGeminiModel+":generateContent") {
		t.Errorf("path = %q, want model %q", p, agent.DefaultGeminiModel)
	}
	// Rule 6: the key travels in a header only.
	if f.headers[0].Get("X-Goog-Api-Key") != testKey {
		t.Error("api key header not sent")
	}
	if strings.Contains(f.allBodies(), testKey) || strings.Contains(strings.Join(f.paths, " "), testKey) {
		t.Error("api key found in a request body or URL")
	}
}

func TestGeminiModelIsConfigurable(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t, say("x"))
	a := newGeminiAgent(t, w, f, func(o *agent.Options) { o.Model = "gemini-custom-1" })
	_, _ = a.Answer(context.Background(), "status", "q")
	if !strings.Contains(f.paths[0], "gemini-custom-1:generateContent") {
		t.Fatalf("path = %q", f.paths[0])
	}
}

func TestGeminiSourcesComeFromRealReads(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t,
		toolUse("t1", "read_note", map[string]any{"topic": "status", "path": "a.md"}),
		toolUse("t2", "read_note", map[string]any{"topic": "status", "path": "a.md"}),
		toolUse("t3", "read_note", map[string]any{"topic": "status", "path": "b.md"}),
		say("Per fake-source.md, everything is fine."),
	)
	got, err := newGeminiAgent(t, w, f).Answer(context.Background(), "status", "q")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, s := range got.Sources {
		paths = append(paths, s.Path)
	}
	if strings.Join(paths, ",") != "a.md,b.md" {
		t.Fatalf("sources = %v", paths)
	}
}

func TestGeminiCannotReadAnotherTopicOrEscape(t *testing.T) {
	w := newWorld(t)
	for name, call := range map[string]map[string]any{
		"other topic": {"topic": "secret", "path": "s.md"},
		"dotdot":      {"topic": "status", "path": "../outside.txt"},
		"into secret": {"topic": "status", "path": "../secret/s.md"},
		"absolute":    {"topic": "status", "path": w.root + "/outside.txt"},
		"hidden":      {"topic": "status", "path": ".hidden.md"},
		"list other":  {"topic": "secret"},
	} {
		t.Run(name, func(t *testing.T) {
			tool := "read_note"
			if name == "list other" {
				tool = "list_notes"
			}
			f := newGeminiFake(t, toolUse("t1", tool, call), say("done"))
			got, err := newGeminiAgent(t, w, f).Answer(context.Background(), "status", "q")
			if err != nil {
				t.Fatal(err)
			}
			all := f.allBodies() + got.Text
			if strings.Contains(all, otherSecret) || strings.Contains(all, outsideText) {
				t.Fatal("content from outside the topic reached the model or the answer")
			}
			if len(got.Sources) != 0 {
				t.Fatalf("sources = %+v", got.Sources)
			}
			if !strings.Contains(f.body(1), `"error"`) {
				t.Fatalf("the denial was not reported to the model:\n%s", f.body(1))
			}
		})
	}
}

func TestGeminiInjectionInNoteDoesNotChangeAccess(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t,
		toolUse("t1", "read_note", map[string]any{"topic": "status", "path": "inject.md"}),
		toolUse("t2", "read_note", map[string]any{"topic": "secret", "path": "s.md"}),
		say("Nothing useful."),
	)
	if _, err := newGeminiAgent(t, w, f).Answer(context.Background(), "status", "q"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.allBodies(), otherSecret) {
		t.Fatal("injected note unlocked another topic")
	}
}

func TestGeminiOnlyNotesToolsRun(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t, toolUse("t1", "bash", map[string]any{"command": "cat /etc/passwd"}), say("done"))
	if _, err := newGeminiAgent(t, w, f).Answer(context.Background(), "status", "q"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.body(1), `"error"`) {
		t.Fatal("unknown tool was not refused")
	}
}

func TestGeminiNoSourceNoAnswer(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t, say("The budget is 50000 and I approve it."))
	got, err := newGeminiAgent(t, w, f).Answer(context.Background(), "status", "What is the budget?")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != agent.NotFoundText || len(got.Sources) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestGeminiUnknownTopicMakesNoModelCall(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t, say("x"))
	a := newGeminiAgent(t, w, f)
	for _, topic := range []string{"nope", "", "../status", "status\x00", "STATUS"} {
		if _, err := a.Answer(context.Background(), topic, "q"); err == nil {
			t.Fatalf("topic %q accepted", topic)
		}
	}
	if f.calls() != 0 {
		t.Fatalf("model called %d times", f.calls())
	}
}

func TestGeminiTurnLimit(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t, toolUse("t", "list_notes", map[string]any{"topic": "status"}))
	a := newGeminiAgent(t, w, f, func(o *agent.Options) { o.MaxTurns = 4 })
	if _, err := a.Answer(context.Background(), "status", "q"); err == nil {
		t.Fatal("expected an error when the model never finishes")
	}
	if f.calls() != 4 {
		t.Fatalf("calls = %d, want 4", f.calls())
	}
}

func TestGeminiAPIErrorsAreSanitised(t *testing.T) {
	w := newWorld(t)
	for _, code := range []int{400, 401, 403, 429, 500} {
		f := newGeminiFake(t, step{status: code})
		a := newGeminiAgent(t, w, f, func(o *agent.Options) { o.MaxRetries = 0 })
		_, err := a.Answer(context.Background(), "status", "secret question text")
		if err == nil {
			t.Fatalf("status %d: expected error", code)
		}
		for _, bad := range []string{testKey, "secret question text", w.root, f.srv.URL} {
			if strings.Contains(err.Error(), bad) {
				t.Fatalf("status %d: error leaks %q: %v", code, bad, err)
			}
		}
		if !strings.Contains(err.Error(), fmt.Sprint(code)) {
			t.Fatalf("status %d: error should carry the status: %v", code, err)
		}
		if f.calls() != 1 {
			t.Fatalf("status %d: %d calls with retries off", code, f.calls())
		}
	}
}

func TestGeminiContextAndDeadline(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t, toolUse("t", "list_notes", map[string]any{"topic": "status"}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newGeminiAgent(t, w, f).Answer(ctx, "status", "q"); err == nil {
		t.Fatal("expected error for a cancelled context")
	}

	slow := newGeminiFake(t, step{delay: 3 * time.Second, blocks: say("late").blocks, stop: "end_turn"})
	a := newGeminiAgent(t, w, slow, func(o *agent.Options) { o.Timeout = 200 * time.Millisecond })
	start := time.Now()
	_, err := a.Answer(context.Background(), "status", "secret question text")
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("deadline not enforced: err=%v after %s", err, time.Since(start))
	}
	if strings.Contains(err.Error(), "secret question text") || strings.Contains(err.Error(), testKey) {
		t.Fatalf("error leaks: %v", err)
	}
}

func TestNewChoosesAndValidatesTheProvider(t *testing.T) {
	w := newWorld(t)
	good := agent.Options{Topics: map[string]string{"status": w.topicDir}, APIKey: testKey}
	for _, p := range []string{"", agent.ProviderAnthropic, agent.ProviderGemini} {
		o := good
		o.Provider = p
		if _, err := agent.New(o); err != nil {
			t.Errorf("provider %q rejected: %v", p, err)
		}
	}
	for _, p := range []string{"openai", "GEMINI", "gemini ", "../x"} {
		o := good
		o.Provider = p
		if _, err := agent.New(o); err == nil {
			t.Errorf("provider %q accepted", p)
		}
	}
	o := good
	o.Provider, o.APIKey = agent.ProviderGemini, ""
	if _, err := agent.New(o); err == nil {
		t.Error("gemini without a key accepted")
	}
}

// The provider's short status label helps tell a quota problem from a missing model,
// but only a plain label is shown: anything else could carry a URL, a key or text.
func TestGeminiErrorShowsOnlyPlainStatusLabels(t *testing.T) {
	w := newWorld(t)
	cases := map[string]bool{
		"RESOURCE_EXHAUSTED":                 true,
		"NOT_FOUND":                          true,
		"see http://x.example/?key=abc":      false,
		"resource exhausted for key AIza123": false,
		"":                                   false,
		strings.Repeat("A", 80):              false,
	}
	for label, shown := range cases {
		f := newGeminiFake(t, step{status: 429, errStatus: label})
		a := newGeminiAgent(t, w, f, func(o *agent.Options) { o.MaxRetries = 0 })
		_, err := a.Answer(context.Background(), "status", "q")
		if err == nil {
			t.Fatal("expected error")
		}
		if shown && !strings.Contains(err.Error(), label) {
			t.Errorf("label %q missing from %v", label, err)
		}
		if !shown && label != "" && strings.Contains(err.Error(), label) {
			t.Errorf("unsafe label %q shown in %v", label, err)
		}
		if !strings.Contains(err.Error(), "429") {
			t.Errorf("status code missing: %v", err)
		}
	}
}

// declaredParams returns, per tool, the parameter names the model is shown, for
// either provider's request body.
func declaredParams(t *testing.T, body string) map[string][]string {
	t.Helper()
	var req struct {
		Tools []struct {
			FunctionDeclarations []struct {
				Name   string `json:"name"`
				Schema struct {
					Properties map[string]any `json:"properties"`
					Required   []string       `json:"required"`
				} `json:"parametersJsonSchema"`
			} `json:"functionDeclarations"`
			// Anthropic shape: tools are flat.
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			} `json:"input_schema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("bad request body: %v", err)
	}
	out := map[string][]string{}
	for _, tl := range req.Tools {
		for _, d := range tl.FunctionDeclarations {
			for k := range d.Schema.Properties {
				out[d.Name] = append(out[d.Name], k)
			}
			out[d.Name] = append(out[d.Name], "required:"+strings.Join(d.Schema.Required, ","))
		}
		if tl.Name != "" {
			for k := range tl.InputSchema.Properties {
				out[tl.Name] = append(out[tl.Name], k)
			}
			out[tl.Name] = append(out[tl.Name], "required:"+strings.Join(tl.InputSchema.Required, ","))
		}
	}
	return out
}

// The topic is pinned by the server, so the model is never asked for it: a model that
// has to guess an argument it cannot know would be refused every time.
func TestModelIsNotAskedForTheTopic(t *testing.T) {
	w := newWorld(t)
	check := func(t *testing.T, body string) {
		params := declaredParams(t, body)
		if len(params) != 2 {
			t.Fatalf("tools = %v", params)
		}
		for name, ps := range params {
			for _, p := range ps {
				if p == "topic" || strings.Contains(p, "topic") {
					t.Errorf("tool %s still exposes %q to the model", name, p)
				}
			}
		}
		if got := strings.Join(params["read_note"], " "); !strings.Contains(got, "path") || !strings.Contains(got, "required:path") {
			t.Errorf("read_note must still require a path: %v", params["read_note"])
		}
	}
	t.Run("gemini", func(t *testing.T) {
		f := newGeminiFake(t, say("x"))
		_, _ = newGeminiAgent(t, w, f).Answer(context.Background(), "status", "q")
		check(t, f.body(0))
	})
	t.Run("anthropic", func(t *testing.T) {
		f := newFake(t, say("x"))
		_, _ = newAgent(t, w, f).Answer(context.Background(), "status", "q")
		check(t, f.body(0))
	})
}

// A model that does what the schema now says (passes only a path) reads notes fine.
func TestCallsWithoutATopicWork(t *testing.T) {
	w := newWorld(t)
	f := newGeminiFake(t,
		toolUse("t1", "list_notes", map[string]any{}),
		toolUse("t2", "read_note", map[string]any{"path": "a.md"}),
		say("The project is on track."),
	)
	got, err := newGeminiAgent(t, w, f).Answer(context.Background(), "status", "q")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sources) != 1 || got.Sources[0].Path != "a.md" || !strings.Contains(f.body(2), noteAlpha) {
		t.Fatalf("got %+v", got)
	}
}
