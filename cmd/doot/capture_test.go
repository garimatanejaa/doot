package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"doot/internal/capture"
	"doot/internal/notes"
)

func TestCaptureListNeedsAnAllowlistAndPrintsNoContent(t *testing.T) {
	var so, se bytes.Buffer
	none := func(string) string { return "" }
	if err := captureCmd(context.Background(), []string{"list"}, none, &so, &se); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("err = %v", err)
	}

	dir := t.TempDir()
	project := filepath.Join(dir, "work", "doot")
	root := filepath.Join(dir, "projects")
	tdir := filepath.Join(root, capture.ProjectDir(project))
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := func(typ, ts, content string) string {
		return `{"type":"` + typ + `","cwd":"` + project + `","timestamp":"` + ts + `","message":{"role":"` + typ + `","content":` + content + `}}`
	}
	body := strings.Join([]string{
		line("user", "2026-11-01T10:00:00Z", `"PRIVATE PROMPT one"`),
		line("assistant", "2026-11-01T10:01:00Z", `[{"type":"text","text":"PRIVATE REPLY"}]`),
		line("user", "2026-11-01T10:02:00Z", `"two"`),
		line("user", "2026-11-01T10:03:00Z", `"three"`),
	}, "\n")
	if err := os.WriteFile(filepath.Join(tdir, "abc.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	allow := filepath.Join(dir, "capture.yaml")
	if err := os.WriteFile(allow, []byte("projects:\n  - name: doot\n    path: "+project+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := captureCmd(context.Background(), []string{"list", "--allowlist", allow, "--transcripts", root}, none, &so, &se); err != nil {
		t.Fatal(err)
	}
	out := so.String()
	if !strings.Contains(out, "doot") || !strings.Contains(out, "abc") || strings.Contains(out, "PRIVATE") {
		t.Fatalf("output:\n%s", out)
	}
}

// writeCaptureWorld makes one allowlisted project with one finished session
// holding a planted key, and returns the allowlist and transcripts root.
func writeCaptureWorld(t *testing.T, summary string) (allow, root, project string) {
	t.Helper()
	dir := t.TempDir()
	project = filepath.Join(dir, "work", "doot")
	root = filepath.Join(dir, "projects")
	tdir := filepath.Join(root, capture.ProjectDir(project))
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := func(typ, ts, content string) string {
		return `{"type":"` + typ + `","cwd":"` + project + `","timestamp":"` + ts + `","message":{"role":"` + typ + `","content":` + content + `}}`
	}
	key := "ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789"
	body := strings.Join([]string{
		line("user", "2026-11-01T10:00:00Z", `"Fix the login bug, key `+key+`"`),
		line("assistant", "2026-11-01T10:01:00Z", `[{"type":"text","text":"Fixed. Still need a test."},{"type":"tool_use","id":"t","name":"Edit","input":{"file_path":"`+project+`/login.go"}}]`),
	}, "\n")
	if err := os.WriteFile(filepath.Join(tdir, "sess-1.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	allow = filepath.Join(dir, "capture.yaml")
	y := "projects:\n  - name: doot\n    path: " + project + "\n"
	if summary != "" {
		y += "    summary: " + summary + "\n"
	}
	if err := os.WriteFile(allow, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	return allow, root, project
}

func TestCaptureCardsWritesRedactedDrafts(t *testing.T) {
	allow, root, _ := writeCaptureWorld(t, "")
	out := filepath.Join(t.TempDir(), "review")
	var so, se bytes.Buffer
	args := []string{"cards", "--allowlist", allow, "--transcripts", root, "--out", out}
	// DOOT_CARD_MODEL alone does not send anything: the project did not opt in.
	env := func(k string) string {
		if k == cardModelEnv {
			return "anthropic"
		}
		return ""
	}
	if err := captureCmd(context.Background(), args, env, &so, &se); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "doot", "2026-11-01-sess-1.md"))
	if err != nil {
		t.Fatalf("%v\n%s", err, so.String())
	}
	card := string(b)
	if strings.Contains(card, "ghp_") || !strings.Contains(card, "[redacted:github_token]") ||
		!strings.Contains(card, "summary: structured") || !strings.Contains(card, "`login.go`") {
		t.Fatalf("card:\n%s", card)
	}
	// A second run leaves the card alone.
	so.Reset()
	if err := captureCmd(context.Background(), args, env, &so, &se); err != nil || !strings.Contains(so.String(), "0 written, 1 already there") {
		t.Fatalf("%v %s", err, so.String())
	}
}

func TestCaptureCardsModelIsOptInAndGetsRedactedText(t *testing.T) {
	allow, root, _ := writeCaptureWorld(t, "model")
	out := t.TempDir()
	args := []string{"cards", "--allowlist", allow, "--transcripts", root, "--out", out}
	var so, se bytes.Buffer

	// A project asks for model summaries but no model is configured: refuse before reading.
	if err := captureCmd(context.Background(), args, func(string) string { return "" }, &so, &se); err == nil ||
		!strings.Contains(err.Error(), cardModelEnv) {
		t.Fatalf("err = %v", err)
	}

	var sent string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "type": "message", "role": "assistant", "model": "claude-sonnet-5-5",
			"content":     []map[string]any{{"type": "text", "text": `{"goal":"Fix the login bug.","decisions":["Patched login.go"],"open_items":["Add a test"]}`}},
			"stop_reason": "end_turn", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
	}))
	defer model.Close()
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)
	env := func(k string) string {
		switch k {
		case cardModelEnv:
			return "anthropic"
		case "ANTHROPIC_API_KEY":
			return "test-key"
		}
		return ""
	}
	se.Reset()
	if err := captureCmd(context.Background(), args, env, &so, &se); err != nil {
		t.Fatal(err)
	}
	if sent == "" || strings.Contains(sent, "ghp_") || !strings.Contains(sent, "redacted:github_token") {
		t.Fatalf("sent to model: %s", sent)
	}
	if !strings.Contains(se.String(), "sent to anthropic") {
		t.Fatalf("no warning: %s", se.String())
	}
	b, _ := os.ReadFile(filepath.Join(out, "doot", "2026-11-01-sess-1.md"))
	if card := string(b); !strings.Contains(card, "summary: model") || !strings.Contains(card, "- Add a test") {
		t.Fatalf("card:\n%s", card)
	}
}

// Acceptance check for task 17, through a running Doot: a session card that is
// still a draft is not visible to a caller even inside a topic folder; once
// approved it is.
func TestDraftCardIsNeverVisibleToACaller(t *testing.T) {
	base, _, token, statusDir := startDootNotes(t)
	// fakeModel always reads status/a.md.
	draft := "---\nproject: doot\nsession: s1\nsource: claude-code-session\nstatus: draft\n---\n\n# Draft\nUNREVIEWED: the project is on track.\n"
	if err := os.WriteFile(filepath.Join(statusDir, "a.md"), []byte(draft), 0o644); err != nil {
		t.Fatal(err)
	}
	ask := func() string {
		var so, se bytes.Buffer
		if err := runAskCommand(context.Background(), []string{"ask", "--to", base, "--topic", "status", "How is it?"}, askEnv(token), &so, &se); err != nil {
			t.Fatalf("%v\n%s", err, so.String())
		}
		return so.String()
	}
	if out := ask(); strings.Contains(out, "a.md") || !strings.Contains(out, "not based on any note") || strings.Contains(out, "UNREVIEWED") {
		t.Fatalf("draft card reached the caller:\n%s", out)
	}
	// A fresh Doot: fakeModel only asks to read on its first call.
	base, _, token, statusDir = startDootNotes(t)
	approved := strings.Replace(draft, "status: draft", "status: approved", 1)
	if err := os.WriteFile(filepath.Join(statusDir, "a.md"), []byte(approved), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := ask(); !strings.Contains(out, "a.md") {
		t.Fatalf("approved card not used:\n%s", out)
	}
}

func TestCaptureReviewApproveReject(t *testing.T) {
	allow, root, project := writeCaptureWorld(t, "")
	// A second session so there is one to approve and one to reject.
	tdir := filepath.Join(root, capture.ProjectDir(project))
	b, _ := os.ReadFile(filepath.Join(tdir, "sess-1.jsonl"))
	if err := os.WriteFile(filepath.Join(tdir, "sess-2.jsonl"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	review, notes := filepath.Join(t.TempDir(), "review"), filepath.Join(t.TempDir(), "sessions")
	none := func(string) string { return "" }
	var so, se bytes.Buffer
	run := func(args ...string) error {
		so.Reset()
		se.Reset()
		return captureCmd(context.Background(), args, none, &so, &se)
	}
	if err := run("cards", "--allowlist", allow, "--transcripts", root, "--out", review); err != nil {
		t.Fatal(err)
	}
	if err := run("review", "--review", review); err != nil || !strings.Contains(so.String(), "doot/2026-11-01-sess-1.md") || !strings.Contains(so.String(), "doot/2026-11-01-sess-2.md") {
		t.Fatalf("%v\n%s", err, so.String())
	}
	if err := run("approve", "--review", review, "doot/2026-11-01-sess-1.md"); err == nil {
		t.Fatal("approved without --notes")
	}
	if err := run("approve", "--review", review, "--notes", notes, "doot/2026-11-01-sess-1.md"); err != nil {
		t.Fatalf("%v %s", err, se.String())
	}
	if err := run("reject", "--review", review, "doot/2026-11-01-sess-2.md"); err != nil {
		t.Fatal(err)
	}
	if err := run("review", "--review", review); err != nil || !strings.Contains(so.String(), "no draft cards") {
		t.Fatalf("%v\n%s", err, so.String())
	}
	// Only the approved card is in the notes, and Doot's reader serves it.
	r := notesReader(notes)
	list, err := r.List(context.Background(), "sessions")
	if err != nil || len(list) != 1 || list[0] != "doot/2026-11-01-sess-1.md" {
		t.Fatalf("%v %v", err, list)
	}
	// Running capture again does not bring either session back.
	if err := run("cards", "--allowlist", allow, "--transcripts", root, "--out", review); err != nil || !strings.Contains(so.String(), "0 written, 2 already there") {
		t.Fatalf("%v\n%s", err, so.String())
	}
}

func notesReader(dir string) notes.Reader {
	return notes.NewFSReader(map[string]string{"sessions": dir})
}
