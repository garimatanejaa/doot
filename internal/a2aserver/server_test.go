package a2aserver_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"doot/internal/a2aserver"
)

// start serves the handler with a card whose public URL is the test server's own address.
func start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	h, err := a2aserver.New(testOptions("http://"+srv.Listener.Addr().String(), newFakeCallers()))
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

// The task's acceptance check: the SDK resolver (what the a2a CLI uses) resolves the card.
func TestAgentCardResolves(t *testing.T) {
	srv := start(t)
	card, err := agentcard.DefaultResolver.Resolve(ctx(t), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if card.Name != "Doot (test owner)" || card.Version != "0.0.1" || card.Description == "" {
		t.Fatalf("card = %+v", card)
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("interfaces = %+v", card.SupportedInterfaces)
	}
	got := card.SupportedInterfaces[0]
	if got.URL != srv.URL+"/invoke" || got.ProtocolBinding != a2a.TransportProtocolJSONRPC {
		t.Fatalf("interface = %+v", got)
	}
}

// Rule 1: unknown callers see only the card. The public card lists no skills, topics or folders.
func TestPublicCardExposesNoSkillsOrTopics(t *testing.T) {
	srv := start(t)
	resp, err := http.Get(srv.URL + "/.well-known/agent-card.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	raw, _ := io.ReadAll(resp.Body)
	var card a2a.AgentCard
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatalf("card is not valid JSON: %v", err)
	}
	if len(card.Skills) != 0 {
		t.Fatalf("public card lists skills: %+v", card.Skills)
	}
	if card.Capabilities.Streaming {
		t.Fatal("streaming advertised but not implemented")
	}
	for _, bad := range []string{"folder", "topics.yaml", "/Users/", "/tmp/"} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("card leaks %q: %s", bad, raw)
		}
	}
}

// Even a known caller gets no answer until policy and the agent exist (tasks 6 and 7).
func TestSendMessageIsNotAnswered(t *testing.T) {
	srv := start(t)
	card, err := agentcard.DefaultResolver.Resolve(ctx(t), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := a2aclient.NewFromCard(ctx(t), card, a2aclient.WithJSONRPCTransport(authedClient(srv, knownToken)))
	if err != nil {
		t.Fatal(err)
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("What is the project status?"))
	res, err := client.SendMessage(ctx(t), &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		return // an error is a refusal, which is fine
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("got an answer message instead of a refusal: %#v", res)
	}
	if task.Status.State != a2a.TaskStateRejected {
		t.Fatalf("task state = %s, want %s", task.Status.State, a2a.TaskStateRejected)
	}
	if len(task.Artifacts) != 0 {
		t.Fatalf("rejected task carries artifacts: %+v", task.Artifacts)
	}
}

func TestOnlyExpectedRoutes(t *testing.T) {
	srv := start(t)
	for _, p := range []string{"/", "/metrics", "/debug/pprof/", "/admin", "/notes", "/topics.yaml"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
	resp, err := http.Get(srv.URL + "/invoke")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Error("GET /invoke returned 200")
	}
}

func TestNewValidatesOptions(t *testing.T) {
	good := testOptions("https://doot.example.com", newFakeCallers())
	if _, err := a2aserver.New(good); err != nil {
		t.Fatalf("good options rejected: %v", err)
	}
	cases := map[string]func(*a2aserver.Options){
		"empty url":       func(o *a2aserver.Options) { o.PublicURL = "" },
		"no scheme":       func(o *a2aserver.Options) { o.PublicURL = "doot.example.com" },
		"ftp scheme":      func(o *a2aserver.Options) { o.PublicURL = "ftp://doot.example.com" },
		"no host":         func(o *a2aserver.Options) { o.PublicURL = "http://" },
		"query":           func(o *a2aserver.Options) { o.PublicURL = "https://h.example.com/?x=1" },
		"fragment":        func(o *a2aserver.Options) { o.PublicURL = "https://h.example.com/#f" },
		"userinfo":        func(o *a2aserver.Options) { o.PublicURL = "https://user:pw@h.example.com" },
		"empty name":      func(o *a2aserver.Options) { o.Name = "" },
		"whitespace name": func(o *a2aserver.Options) { o.Name = "  " },
		"no callers":      func(o *a2aserver.Options) { o.Callers = nil }, // fail closed
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			o := good
			mutate(&o)
			h, err := a2aserver.New(o)
			if err == nil {
				t.Fatalf("expected error, got handler %v", h)
			}
			if strings.Contains(err.Error(), "pw") {
				t.Fatalf("error leaks credentials: %v", err)
			}
		})
	}
}

// A trailing slash on the public URL must not produce "//invoke".
func TestPublicURLTrailingSlash(t *testing.T) {
	h, err := a2aserver.New(testOptions("https://h.example.com/", newFakeCallers()))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/agent-card.json", nil))
	var card a2a.AgentCard
	if err := json.Unmarshal(rec.Body.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	if card.SupportedInterfaces[0].URL != "https://h.example.com/invoke" {
		t.Fatalf("url = %q", card.SupportedInterfaces[0].URL)
	}
}
