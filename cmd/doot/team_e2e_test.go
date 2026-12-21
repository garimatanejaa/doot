package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"doot/internal/approval"
	"doot/internal/cmux"
	"doot/internal/config"
	"doot/internal/contacts"
	"doot/internal/desk"
	"doot/internal/outbox"
	"doot/internal/pane"
)

// Acceptance check for task 21: one agent asks two topics of a real Doot. The
// second question waits for a yes in the pane, then for the owner's approval,
// and the approved answer reaches the agent. Requests are signed; no token is
// used anywhere.
func TestAgentToAgentThroughThePane(t *testing.T) {
	ctx := context.Background()
	base, owner, _, statusDir := startDootNotes(t)
	home := t.TempDir()
	env := envMap(map[string]string{contacts.HomeEnv: home, "CMUX_SURFACE_ID": "S-1"})
	run := func(args ...string) string {
		t.Helper()
		var so, se bytes.Buffer
		if err := runTeamCommand(ctx, args, env, &so, &se); err != nil {
			t.Fatalf("%q: %v\n%s%s", args, err, so.String(), se.String())
		}
		return so.String()
	}

	// Swap a public key for a caller id, as two people would.
	pub := regexp.MustCompile(`Your public key: (\S+)`).FindStringSubmatch(run("colleague", "key"))
	var so, se bytes.Buffer
	db := config.Env{DBPath: filepath.Join(filepath.Dir(statusDir), "doot.db"), PublicURL: "https://alice.example.com"}
	if err := runCLI(ctx, []string{"caller", "add", "--name", "Priya", "--topics", "status,review", "--public-key", pub[1]}, db, &so, &se); err != nil {
		t.Fatal(err)
	}
	cmd := regexp.MustCompile(`doot colleague add .* --url https://alice\.example\.com --caller (c_[0-9a-f]+)`).FindStringSubmatch(so.String())
	if cmd == nil {
		t.Fatalf("no command to pass on:\n%s", so.String())
	}
	if out := run("colleague", "add", "alice", "--name", "Alice", "--url", base, "--caller", cmd[1]); !strings.Contains(out, "status") || !strings.Contains(out, "review") {
		t.Fatalf("topics not listed:\n%s", out)
	}

	// The agent's side, over MCP.
	d, err := teamDesk(env)
	if err != nil {
		t.Fatal(err)
	}
	ct, st := mcp.NewInMemoryTransports()
	ss, err := desk.NewServer(d).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		if res.IsError {
			t.Fatalf("%s: %s", name, b.String())
		}
		return b.String()
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("%+v %v", tools, err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "ask_colleague" && tool.Annotations.ReadOnlyHint {
			t.Error("asking is marked read-only, but it sends words to someone else")
		}
	}
	if out := call("list_colleagues", map[string]any{}); !strings.Contains(out, `Alice (id "alice")`) || !strings.Contains(out, `topic "review"`) {
		t.Fatalf("%s", out)
	}
	if out := call("ask_colleague", map[string]any{"colleague": "alice", "topic": "status", "question": "How is it?"}); !strings.Contains(out, "The project is on track.") {
		t.Fatalf("%s", out)
	}
	out := call("ask_colleague", map[string]any{"colleague": "alice", "topic": "review", "question": "Can we ship in June?"})
	if !strings.Contains(out, "Not sent yet") {
		t.Fatalf("a question after a reply was sent without a yes:\n%s", out)
	}
	ref := regexp.MustCompile(`q-[a-z2-7]{10}`).FindString(out)

	// The pane, with cmux played by a recorder and Alice's own page connected.
	var said []string
	alerts := cmux.Find(env, func(string) (string, error) { return "/bin/cmux", nil },
		func(_ context.Context, _ string, args ...string) error {
			said = append(said, strings.Join(args, " "))
			return nil
		})
	box, err := outbox.Open(filepath.Join(home, "asks"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	const ownerToken = "owner-token-0123456789abcdefghijklmnopqrstuv"
	watch := pane.Watch(owner, approval.WatchKey(ownerToken))
	now := time.Now()
	p := pane.New(pane.Options{
		Box: box, Connect: newDialer(home, env).connectID, Incoming: watch, OwnerURL: owner, Alerts: alerts,
		Lead: func() bool { return true }, Now: func() time.Time { return now }, Width: func() int { return 80 },
	})
	p.Refresh(ctx)
	if s := p.Screen(); !strings.Contains(s, "Your agent wants to send") || !strings.Contains(s, "Can we ship in June?") {
		t.Fatalf("%s", s)
	}
	if in, err := watch(ctx); err != nil || len(in) != 0 {
		t.Fatalf("the question arrived before the yes: %+v %v", in, err)
	}
	if act := p.Command(ctx, "1 send"); act != nil {
		act()
	}
	p.Refresh(ctx)
	if s := p.Screen(); !strings.Contains(s, "Waiting for your approval") || !strings.Contains(s, "Priya, review") {
		t.Fatalf("the owner side does not show it:\n%s", s)
	}

	// Alice approves on her page, with her password.
	do := func(method, path string, form url.Values) string {
		t.Helper()
		req, _ := http.NewRequest(method, owner+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth("owner", ownerToken)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	in, err := watch(ctx)
	if err != nil || len(in) != 1 {
		t.Fatalf("%+v %v", in, err)
	}
	csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(do("GET", "/request/"+in[0].ID, nil))
	do("POST", "/request/"+in[0].ID+"/approve", url.Values{"text": {"Yes, on track for June."}, "csrf": {csrf[1]}})

	now = now.Add(time.Minute)
	p.Refresh(ctx)
	if !slices.ContainsFunc(said, func(s string) bool { return strings.HasPrefix(s, "notify --title=Alice answered") }) ||
		!slices.ContainsFunc(said, func(s string) bool { return strings.HasPrefix(s, "agent message S-1") && strings.Contains(s, ref) }) {
		t.Fatalf("no word of the answer: %q", said)
	}
	for _, s := range said {
		if strings.Contains(s, "on track for June") {
			t.Errorf("the answer itself was put in a message: %q", s)
		}
	}
	if out := call("check_answer", map[string]any{"ref": ref}); !strings.Contains(out, "Reviewed and approved by Alice") || !strings.Contains(out, "Yes, on track for June.") {
		t.Fatalf("%s", out)
	}
}
