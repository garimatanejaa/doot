package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"doot/internal/config"
	"doot/internal/store"
)

// fakeModel plays the Anthropic API: first turn reads a.md, second turn answers.
func fakeModel(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		content := []map[string]any{{"type": "tool_use", "id": "t1", "name": "read_note",
			"input": map[string]any{"topic": "status", "path": "a.md"}}}
		stop := "tool_use"
		if n > 1 {
			content = []map[string]any{{"type": "text", "text": "The project is on track."}}
			stop = "end_turn"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant", "model": "claude-sonnet-5-5",
			"content": content, "stop_reason": stop, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The whole chain through run(): token -> gate -> agent -> answer, and refusals never reach the model.
func TestRunWiresAuthPolicyAndAgent(t *testing.T) {
	var modelCalls atomic.Int32
	model := fakeModel(t, &modelCalls)
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)

	dir := t.TempDir()
	for _, d := range []string{"status", "other"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "status", "a.md"), []byte("on track"), 0o644); err != nil {
		t.Fatal(err)
	}
	topics := filepath.Join(dir, "topics.yaml")
	yaml := "topics:\n" +
		"  - name: status\n    description: Project status\n    folder: status\n    mode: auto\n" +
		"  - name: other\n    description: Not for this caller\n    folder: other\n    mode: auto\n"
	if err := os.WriteFile(topics, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}

	ln := listen(t)
	env := envFor(ln, topics)

	// Provision a caller allowed only "status", the way the CLI does.
	db, err := store.Open(context.Background(), env.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := store.NewToken()
	if _, err := db.AddCaller(context.Background(), "Alice", []string{"status"}, store.HashToken(token)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, env, ln) }()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("run did not stop")
			}
		})
	}
	defer stop()

	base := "http://" + ln.Addr().String()
	var card *a2a.AgentCard
	for i := 0; i < 50; i++ {
		card, err = agentcard.DefaultResolver.Resolve(context.Background(), base)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	authed := &http.Client{Transport: bearerRT{token: token, base: http.DefaultTransport}}
	cl, err := a2aclient.NewFromCard(context.Background(), card, a2aclient.WithJSONRPCTransport(authed))
	if err != nil {
		t.Fatal(err)
	}

	// Skills: only this caller's allowed topic.
	ext, err := cl.GetExtendedAgentCard(context.Background(), &a2a.GetExtendedAgentCardRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ext.Skills) != 1 || ext.Skills[0].ID != "status" {
		t.Fatalf("skills = %+v", ext.Skills)
	}

	send := func(topic string) *a2a.Task {
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("How is the project?"))
		msg.Metadata = map[string]any{"skill": topic}
		res, err := cl.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
		if err != nil {
			t.Fatal(err)
		}
		task, ok := res.(*a2a.Task)
		if !ok {
			t.Fatalf("result = %#v", res)
		}
		return task
	}

	// A topic that exists but is not this caller's: rejected, model untouched.
	refused := send("other")
	if refused.Status.State != a2a.TaskStateRejected {
		t.Fatalf("other: state = %s", refused.Status.State)
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("model called %d times for a refused topic", modelCalls.Load())
	}

	// The allowed topic is answered from the notes.
	task := send("status")
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("status: state = %s", task.Status.State)
	}
	b, _ := json.Marshal(task)
	if !strings.Contains(string(b), "on track") || !strings.Contains(string(b), "a.md") {
		t.Fatalf("answer or source missing: %s", b)
	}

	// Every request and reply is in the audit trail, in a real SQLite file.
	stop()
	trail := trailOf(t, env.DBPath)
	if got := eventNames(trail[string(refused.ID)]); got != "received,mode_decided,delivered" {
		t.Errorf("refused request events = %s", got)
	}
	ans := trail[string(task.ID)]
	if got := eventNames(ans); got != "received,mode_decided,drafted,delivered" {
		t.Errorf("answered request events = %s", got)
	}
	if ans["question"] != "How is the project?" || ans["state"] != "completed" || ans["mode"] != "auto" ||
		ans["caller_name"] != "Alice" || !strings.Contains(ans["final_text"].(string), "on track") {
		t.Errorf("answered request = %v", ans)
	}
	if trail[string(refused.ID)]["state"] != "rejected" {
		t.Errorf("refused request = %v", trail[string(refused.ID)])
	}

	// The label is added in code, from DOOT_OWNER_NAME.
	for _, want := range []string{"DOOT ANSWER LABEL", "From Alice's agent", "Not verified by Alice", "not a commitment"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("label text %q missing: %s", want, b)
		}
	}
}

type bearerRT struct {
	token string
	base  http.RoundTripper
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

// The owner's page, end to end: a caller asks an ask-mode topic, the owner edits and
// approves it (or rejects another) through the page, and the asker collects the result.
func TestOwnerDecidesThroughThePage(t *testing.T) {
	var modelCalls atomic.Int32
	model := fakeModel(t, &modelCalls)
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "status"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "status", "a.md"), []byte("on track"), 0o644); err != nil {
		t.Fatal(err)
	}
	topics := filepath.Join(dir, "topics.yaml")
	if err := os.WriteFile(topics, []byte("topics:\n  - name: status\n    description: Status\n    folder: status\n    mode: ask\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ln, ownerLn := listen(t), listen(t)
	env := envFor(ln, topics)
	pings := make(chan string, 10)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		pings <- string(b)
	}))
	defer webhook.Close()
	env.NotifyURL = webhook.URL + "/SECRET-HOOK-KEY"
	env.NotifyFormat = "text"
	env.OwnerURL = "http://" + ownerLn.Addr().String()
	db, err := store.Open(context.Background(), env.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := store.NewToken()
	if _, err := db.AddCaller(context.Background(), "Bob Colleague", []string{"status"}, store.HashToken(token)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runWith(ctx, env, ln, ownerLn) }()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("run did not stop")
			}
		})
	}
	defer stop()

	base := "http://" + ln.Addr().String()
	owner := "http://" + ownerLn.Addr().String()
	var card *a2a.AgentCard
	for i := 0; i < 50; i++ {
		card, err = agentcard.DefaultResolver.Resolve(context.Background(), base)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	cl, err := a2aclient.NewFromCard(context.Background(), card, a2aclient.WithJSONRPCTransport(
		&http.Client{Transport: bearerRT{token: token, base: http.DefaultTransport}}))
	if err != nil {
		t.Fatal(err)
	}
	ask := func(q string) *a2a.Task {
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(q))
		msg.Metadata = map[string]any{"skill": "status"}
		res, err := cl.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
		if err != nil {
			t.Fatal(err)
		}
		task, ok := res.(*a2a.Task)
		if !ok {
			t.Fatalf("result = %#v", res)
		}
		return task
	}
	follow := func(task *a2a.Task) *a2a.Task {
		res, err := cl.SendMessage(context.Background(), &a2a.SendMessageRequest{
			Message: a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("any update?"))})
		if err != nil {
			t.Fatal(err)
		}
		return res.(*a2a.Task)
	}
	ownerReq := func(method, path string, form url.Values, withAuth bool) (int, string, http.Header) {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, _ := http.NewRequest(method, owner+path, body)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if withAuth {
			req.SetBasicAuth("owner", env.OwnerToken)
		}
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}

	// 1. The asker's task waits; the model drafted once.
	first := ask("How is the project?")
	if first.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("state = %s, want input-required", first.Status.State)
	}
	if modelCalls.Load() != 2 { // a tool turn and a text turn make up one draft
		t.Fatalf("model calls = %d", modelCalls.Load())
	}

	// The owner got a ping with a link to the request, and no content.
	select {
	case body := <-pings:
		if !strings.Contains(body, env.OwnerURL+"/request/"+string(first.ID)) {
			t.Fatalf("ping lacks the link: %q", body)
		}
		for _, bad := range []string{"How is the project?", "on track", "Bob Colleague"} {
			if strings.Contains(body, bad) {
				t.Fatalf("ping leaks %q: %q", bad, body)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no ping reached the webhook")
	}

	// 2. The owner page is on its own listener and needs the owner token.
	if code, _, _ := ownerReq("GET", "/", nil, false); code != http.StatusUnauthorized {
		t.Fatalf("owner page without auth = %d", code)
	}
	if resp, err := http.Get(base + "/request/" + string(first.ID)); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("owner page is reachable on the public listener: %d", resp.StatusCode)
		}
	}
	req, _ := http.NewRequest("GET", owner+"/", nil)
	req.Header.Set("Authorization", "Bearer "+token) // a caller's token is not the owner's
	if r, err := http.DefaultClient.Do(req); err == nil {
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("a caller token opened the owner page: %d", r.StatusCode)
		}
	}

	// 3. The owner sees it, edits and approves.
	code, listing, _ := ownerReq("GET", "/", nil, true)
	if code != http.StatusOK || !strings.Contains(listing, "How is the project?") || !strings.Contains(listing, "Bob Colleague") {
		t.Fatalf("listing (%d):\n%s", code, listing)
	}
	if got := follow(first); got.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("state before the owner decides = %s", got.Status.State)
	}
	_, detail, _ := ownerReq("GET", "/request/"+string(first.ID), nil, true)
	csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(detail)
	if csrf == nil || !strings.Contains(detail, "The project is on track.") {
		t.Fatalf("detail page:\n%s", detail)
	}
	if code, _, _ := ownerReq("POST", "/request/"+string(first.ID)+"/approve",
		url.Values{"text": {"Edited by Alice: on track for June."}, "csrf": {csrf[1]}}, true); code != http.StatusSeeOther {
		t.Fatalf("approve = %d", code)
	}
	got := follow(first)
	if got.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("state after approval = %s", got.Status.State)
	}
	b, _ := json.Marshal(got)
	for _, want := range []string{"Edited by Alice: on track for June.", "Reviewed and approved by Alice", "a.md"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("approved answer lacks %q: %s", want, b)
		}
	}
	if strings.Contains(string(b), "Not verified") {
		t.Errorf("approved answer carries the unapproved wording: %s", b)
	}

	// 4. A second question the owner rejects.
	second := ask("What about the budget?")
	_, detail, _ = ownerReq("GET", "/request/"+string(second.ID), nil, true)
	csrf = regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(detail)
	if csrf == nil {
		t.Fatalf("no csrf:\n%s", detail)
	}
	if code, _, _ := ownerReq("POST", "/request/"+string(second.ID)+"/reject", url.Values{"csrf": {csrf[1]}}, true); code != http.StatusSeeOther {
		t.Fatalf("reject = %d", code)
	}
	if got := follow(second); got.Status.State != a2a.TaskStateRejected {
		t.Fatalf("state after rejection = %s", got.Status.State)
	}

	// The whole story is in the audit trail, including the owner's decisions.
	stop()
	trail := trailOf(t, env.DBPath)
	one, two := trail[string(first.ID)], trail[string(second.ID)]
	if got := eventNames(one); got != "received,mode_decided,drafted,queued,edited,delivered" {
		t.Errorf("edited request events = %s", got)
	}
	if one["verdict"] != "edited" || one["state"] != "completed" || one["mode"] != "ask" ||
		one["final_text"] != "Edited by Alice: on track for June." ||
		!strings.Contains(one["draft_text"].(string), "on track") || one["decided_at"] == nil {
		t.Errorf("edited request = %v", one)
	}
	if got := eventNames(two); got != "received,mode_decided,drafted,queued,rejected,delivered" {
		t.Errorf("rejected request events = %s", got)
	}
	if two["verdict"] != "rejected" || two["state"] != "rejected" {
		t.Errorf("rejected request = %v", two)
	}
	// Neither the caller's token nor any hash is in the export.
	var out, errb bytes.Buffer
	_ = runCLI(context.Background(), []string{"audit", "export"}, config.Env{DBPath: env.DBPath}, &out, &errb)
	for _, bad := range []string{token, store.HashToken(token), env.OwnerToken, env.AnthropicKey} {
		if strings.Contains(out.String(), bad) {
			t.Errorf("the export contains a secret")
		}
	}
}

// trailOf exports the audit trail through the CLI and returns, per request id, its events and the request fields.
func trailOf(t *testing.T, dbPath string) map[string]map[string]any {
	t.Helper()
	var out, errb bytes.Buffer
	if err := runCLI(context.Background(), []string{"audit", "export"}, config.Env{DBPath: dbPath}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	res := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad export line: %v\n%s", err, line)
		}
		res[m["id"].(string)] = m
	}
	return res
}

func eventNames(m map[string]any) string {
	var names []string
	for _, e := range m["events"].([]any) {
		names = append(names, e.(map[string]any)["event"].(string))
	}
	return strings.Join(names, ",")
}

// fakeGeminiModel plays the Gemini API: first turn reads a.md, second turn answers.
func fakeGeminiModel(t *testing.T, calls *atomic.Int32, keySeen chan<- string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		select {
		case keySeen <- r.Header.Get("X-Goog-Api-Key"):
		default:
		}
		part := map[string]any{"functionCall": map[string]any{"name": "read_note",
			"args": map[string]any{"topic": "status", "path": "a.md"}}}
		if n > 1 {
			part = map[string]any{"text": "The project is on track."}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{"content": map[string]any{"role": "model", "parts": []map[string]any{part}},
				"finishReason": "STOP", "index": 0}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The same chain through run(), with Gemini as the model.
func TestRunAnswersWithGemini(t *testing.T) {
	var modelCalls atomic.Int32
	keySeen := make(chan string, 4)
	model := fakeGeminiModel(t, &modelCalls, keySeen)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", model.URL)

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "status"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "status", "a.md"), []byte("on track"), 0o644); err != nil {
		t.Fatal(err)
	}
	topics := filepath.Join(dir, "topics.yaml")
	if err := os.WriteFile(topics, []byte("topics:\n  - name: status\n    description: Status\n    folder: status\n    mode: auto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ln := listen(t)
	env := envFor(ln, topics)
	env.ModelProvider, env.GeminiKey, env.AnthropicKey = "gemini", "gemini-test-key", ""

	db, err := store.Open(context.Background(), env.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := store.NewToken()
	if _, err := db.AddCaller(context.Background(), "Bob", []string{"status"}, store.HashToken(token)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, env, ln) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("run did not stop")
		}
	}()

	base := "http://" + ln.Addr().String()
	var card *a2a.AgentCard
	for i := 0; i < 50; i++ {
		card, err = agentcard.DefaultResolver.Resolve(context.Background(), base)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	cl, err := a2aclient.NewFromCard(context.Background(), card, a2aclient.WithJSONRPCTransport(
		&http.Client{Transport: bearerRT{token: token, base: http.DefaultTransport}}))
	if err != nil {
		t.Fatal(err)
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("How is the project?"))
	msg.Metadata = map[string]any{"skill": "status"}
	res, err := cl.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*a2a.Task)
	if !ok || task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("result = %#v", res)
	}
	b, _ := json.Marshal(task)
	for _, want := range []string{"on track", "a.md", "DOOT ANSWER LABEL", "Not verified by Alice"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("answer lacks %q: %s", want, b)
		}
	}
	if got := <-keySeen; got != "gemini-test-key" {
		t.Errorf("the Gemini key was not sent to the Gemini API: %q", got)
	}
}

// The public home page is served by the real service when enabled, and absent when it is not.
func TestRunServesTheHomePageOnlyWhenEnabled(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		ln := listen(t)
		env := envFor(ln, writeTopics(t, goodTopics))
		env.HomePage = enabled
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- run(ctx, env, ln) }()

		base := "http://" + ln.Addr().String()
		var code int
		var body string
		var csp string
		for i := 0; i < 50; i++ {
			resp, err := http.Get(base + "/")
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				code, body, csp = resp.StatusCode, string(b), resp.Header.Get("Content-Security-Policy")
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if enabled {
			if code != http.StatusOK || !strings.Contains(body, "Doot") || !strings.Contains(csp, "default-src 'none'") {
				t.Errorf("enabled: GET / = %d, csp %q, body %q", code, csp, body)
			}
		} else if code != http.StatusNotFound {
			t.Errorf("disabled: GET / = %d, want 404", code)
		}
		// Either way the agent card is there and names no topics.
		resp, err := http.Get(base + "/.well-known/agent-card.json")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Errorf("agent card: %v %v", resp, err)
		} else {
			resp.Body.Close()
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("run did not stop")
		}
	}
}
