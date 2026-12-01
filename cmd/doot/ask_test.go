package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"doot/internal/store"
)

// startDoot runs a real Doot with one ask-mode topic and one auto topic and
// returns its public URL, its owner page URL and a caller token.
func startDoot(t *testing.T) (base, owner, token string) {
	t.Helper()
	base, owner, token, _ = startDootNotes(t)
	return base, owner, token
}

// startDootNotes is startDoot that also returns the notes folder of the
// "status" topic.
func startDootNotes(t *testing.T) (base, owner, token, statusDir string) {
	t.Helper()
	var modelCalls atomic.Int32
	t.Setenv("ANTHROPIC_BASE_URL", fakeModel(t, &modelCalls).URL)
	dir := t.TempDir()
	for _, d := range []string{"status", "review"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, d, "a.md"), []byte("on track"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	topics := filepath.Join(dir, "topics.yaml")
	// fakeModel always asks for status/a.md; the agent pins reads to the asked topic.
	yaml := "topics:\n" +
		"  - name: status\n    description: Status\n    folder: status\n    mode: auto\n" +
		"  - name: review\n    description: Needs review\n    folder: status\n    mode: ask\n"
	if err := os.WriteFile(topics, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, ownerLn := listen(t), listen(t)
	env := envFor(ln, topics)
	db, err := store.Open(context.Background(), env.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	token, _ = store.NewToken()
	if _, err := db.AddCaller(context.Background(), "Bob", []string{"status", "review"}, store.HashToken(token)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runWith(ctx, env, ln, ownerLn) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("run did not stop")
		}
	})
	base = "http://" + ln.Addr().String()
	for i := 0; i < 50; i++ {
		if r, err := http.Get(base + "/.well-known/agent-card.json"); err == nil {
			r.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return base, "http://" + ownerLn.Addr().String(), token, filepath.Join(dir, "status")
}

func askEnv(token string) func(string) string {
	return func(k string) string {
		if k == askTokenEnv {
			return token
		}
		return ""
	}
}

// Acceptance check for task 14: against a running Doot, `doot ask` sends the
// question, keeps checking while the owner reviews it, and prints the labeled
// answer once the owner approves.
func TestAskWaitsForTheOwnerAndPrintsTheLabeledAnswer(t *testing.T) {
	base, owner, token := startDoot(t)

	type out struct {
		stdout string
		err    error
	}
	res := make(chan out, 1)
	go func() {
		var so, se bytes.Buffer
		err := runAskCommand(context.Background(),
			[]string{"ask", "--to", base, "--topic", "review", "--poll", "50ms", "--wait", "20s", "How", "is", "the", "project?"},
			askEnv(token), &so, &se)
		res <- out{so.String(), err}
	}()

	// The owner finds the request on the page and approves an edited answer.
	ownerDo := func(method, path string, form url.Values) string {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, _ := http.NewRequest(method, owner+path, body)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		req.SetBasicAuth("owner", "owner-token-0123456789abcdefghijklmnopqrstuv")
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	link := regexp.MustCompile(`/request/([A-Za-z0-9_-]+)`)
	var id string
	for i := 0; i < 100 && id == ""; i++ {
		if m := link.FindStringSubmatch(ownerDo("GET", "/", nil)); m != nil {
			id = m[1]
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if id == "" {
		t.Fatal("the question never reached the owner's page")
	}
	time.Sleep(200 * time.Millisecond) // let the asker check a few times while it waits
	csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(ownerDo("GET", "/request/"+id, nil))
	if csrf == nil {
		t.Fatal("no csrf token on the request page")
	}
	ownerDo("POST", "/request/"+id+"/approve", url.Values{"text": {"On track for June."}, "csrf": {csrf[1]}})

	var got out
	select {
	case got = <-res:
	case <-time.After(15 * time.Second):
		t.Fatal("doot ask did not return")
	}
	if got.err != nil {
		t.Fatalf("ask: %v\n%s", got.err, got.stdout)
	}
	for _, want := range []string{"Reviewed and approved by Alice", "On track for June.", "From Alice's agent", "Task: " + id} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, got.stdout)
		}
	}
	if strings.Index(got.stdout, "Reviewed and approved") > strings.Index(got.stdout, "On track for June.") {
		t.Errorf("label after answer:\n%s", got.stdout)
	}
	if strings.Contains(got.stdout, token) {
		t.Error("token printed")
	}
}

func TestAskAutoTopicAnswersAtOnce(t *testing.T) {
	base, _, token := startDoot(t)
	var so, se bytes.Buffer
	err := runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "status", "How is it?"}, askEnv(token), &so, &se)
	if err != nil || !strings.Contains(so.String(), "The project is on track.") || !strings.Contains(so.String(), "Not verified") {
		t.Fatalf("err %v\n%s", err, so.String())
	}
}

func TestAskReportsWhatDidNotAnswer(t *testing.T) {
	base, _, token := startDoot(t)

	// An unlisted topic is declined; the command exits non-zero.
	var so, se bytes.Buffer
	err := runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "secret", "q"}, askEnv(token), &so, &se)
	if !errors.Is(err, errNotAnswered) || !strings.Contains(so.String(), "Declined") {
		t.Fatalf("err %v\n%s", err, so.String())
	}

	// Without waiting, an ask topic prints how to check again.
	so.Reset()
	err = runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "review", "--wait", "0", "q"}, askEnv(token), &so, &se)
	if !errors.Is(err, errNotAnswered) || !strings.Contains(so.String(), "Still waiting") || !strings.Contains(so.String(), "--check ") {
		t.Fatalf("err %v\n%s", err, so.String())
	}

	// A wrong token is an error that does not repeat the token.
	so.Reset()
	err = runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "status", "q"}, askEnv("wrong-SECRET-token-0123456789"), &so, &se)
	if err == nil || errors.Is(err, errNotAnswered) || strings.Contains(err.Error()+so.String(), "SECRET") {
		t.Fatalf("err %v\n%s", err, so.String())
	}

	// No token at all.
	if err := runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "status", "q"}, askEnv(""), &so, &se); err == nil {
		t.Fatal("asked without a token")
	}
}
