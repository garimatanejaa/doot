package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

func rec(typ, cwd string, at time.Duration, msg any, extra map[string]any) string {
	r := map[string]any{"type": typ, "sessionId": "s", "timestamp": t0.Add(at).Format(time.RFC3339Nano)}
	if cwd != "" {
		r["cwd"] = cwd
		r["gitBranch"] = "main"
	}
	if msg != nil {
		r["message"] = msg
	}
	for k, v := range extra {
		r[k] = v
	}
	b, _ := json.Marshal(r)
	return string(b)
}

func user(cwd string, at time.Duration, text string) string {
	return rec("user", cwd, at, map[string]any{"role": "user", "content": text}, nil)
}

func assistant(cwd string, at time.Duration, blocks ...map[string]any) string {
	return rec("assistant", cwd, at, map[string]any{"role": "assistant", "content": blocks}, nil)
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func toolUse(name, path string) map[string]any {
	return map[string]any{"type": "tool_use", "id": "t", "name": name, "input": map[string]any{"file_path": path, "content": "SECRET FILE BODY"}}
}

// session is a realistic, non-trivial session in project dir.
func session(dir string) []string {
	return []string{
		rec("ai-title", "", 0, nil, map[string]any{"aiTitle": "Add output redactor"}),
		user(dir, 0, "Build the output redactor, task 8b."),
		assistant(dir, time.Minute, map[string]any{"type": "thinking", "thinking": "PRIVATE THOUGHTS"}, text("Plan: scrub keys and card numbers."),
			toolUse("Write", filepath.Join(dir, "internal/redact/redact.go")), toolUse("Read", "/etc/passwd")),
		rec("user", dir, 2*time.Minute, map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t", "content": "TOOL OUTPUT ghp_" + strings.Repeat("a", 36)}}}, nil),
		user(dir, 3*time.Minute, "Also my key is ghp_"+strings.Repeat("b", 36)+" do not leak it"),
		rec("user", dir, 3*time.Minute, map[string]any{"role": "user", "content": "<command-name>/clear</command-name>"}, nil),
		rec("user", dir, 3*time.Minute, map[string]any{"role": "user", "content": "meta"}, map[string]any{"isMeta": true}),
		assistant(dir, 4*time.Minute, text("Done. Decided to fail closed."), toolUse("Edit", filepath.Join(dir, "CHANGELOG.md")),
			toolUse("Edit", "/Users/x/.ssh/config")),
		user(dir, 5*time.Minute, "Ship it."),
		assistant(dir, 6*time.Minute, text("Tests pass.")),
		rec("api-request-blob", "", 0, map[string]any{"role": "user", "content": "API BLOB CONTENT"}, nil),
	}
}

type world struct {
	root  string // transcripts root (like ~/.claude/projects)
	allow string // allowlisted project path
	other string // project not on the allowlist
}

func newWorld(t *testing.T) world {
	t.Helper()
	base := t.TempDir()
	w := world{root: filepath.Join(base, "projects"), allow: filepath.Join(base, "work", "doot"), other: filepath.Join(base, "work", "secret")}
	writeSession(t, w.root, w.allow, "11111111-aaaa", session(w.allow))
	writeSession(t, w.root, w.other, "22222222-bbbb", session(w.other))
	return w
}

func writeSession(t *testing.T, root, project, id string, lines []string) string {
	t.Helper()
	dir := filepath.Join(root, ProjectDir(project))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func opts(w world) Options {
	return Options{Root: w.root, Projects: []Project{{Name: "doot", Path: w.allow}}, Now: func() time.Time { return t0.Add(24 * time.Hour) }}
}

func collectAll(t *testing.T, o Options) ([]Input, []string) {
	t.Helper()
	var opened []string
	o.onOpen = func(p string) { opened = append(opened, p) }
	in, err := Collect(o)
	if err != nil {
		t.Fatal(err)
	}
	return in, opened
}

// Acceptance check for task 15.
func TestAllowlistedSessionYieldsOneInput(t *testing.T) {
	w := newWorld(t)
	in, opened := collectAll(t, opts(w))
	if len(in) != 1 {
		t.Fatalf("inputs = %d, want 1: %+v", len(in), in)
	}
	got := in[0]
	if got.Project != "doot" || got.SessionID != "11111111-aaaa" || got.Branch != "main" || got.Title != "Add output redactor" {
		t.Fatalf("input = %+v", got)
	}
	if !got.Start.Equal(t0) || !got.End.Equal(t0.Add(6*time.Minute)) {
		t.Fatalf("times %s %s", got.Start, got.End)
	}
	if len(got.Prompts) != 3 || got.Prompts[0] != "Build the output redactor, task 8b." || got.Prompts[2] != "Ship it." {
		t.Fatalf("prompts = %q", got.Prompts)
	}
	if len(got.Replies) != 3 || got.Replies[1] != "Done. Decided to fail closed." {
		t.Fatalf("replies = %q", got.Replies)
	}
	if strings.Join(got.FilesEdited, ",") != "CHANGELOG.md,internal/redact/redact.go" {
		t.Fatalf("files = %q", got.FilesEdited)
	}
	if strings.Join(got.Tools, ",") != "Edit,Read,Write" {
		t.Fatalf("tools = %q", got.Tools)
	}
	// The key in the prompt is redacted before it leaves Collect.
	if !strings.Contains(got.Prompts[1], "[redacted:github_token]") || got.Redactions["github_token"] != 1 {
		t.Fatalf("prompt %q redactions %v", got.Prompts[1], got.Redactions)
	}
	all, _ := json.Marshal(got)
	for _, bad := range []string{"ghp_", "PRIVATE THOUGHTS", "TOOL OUTPUT", "SECRET FILE BODY", "API BLOB", "/clear", "meta", ".ssh", "/etc/passwd", "secret"} {
		if strings.Contains(string(all), bad) {
			t.Errorf("input holds %q: %s", bad, all)
		}
	}
	assertInside(t, w, opened)
}

func assertInside(t *testing.T, w world, opened []string) {
	t.Helper()
	if len(opened) == 0 {
		t.Fatal("nothing opened")
	}
	allowed := filepath.Join(w.root, ProjectDir(w.allow))
	for _, p := range opened {
		if p != allowed && !strings.HasPrefix(p, allowed+string(filepath.Separator)) {
			t.Errorf("opened outside the allowlist: %s", p)
		}
	}
}

func TestNotAllowlistedYieldsNothing(t *testing.T) {
	w := newWorld(t)
	o := opts(w)
	o.Projects = nil
	in, opened := collectAll(t, o)
	if len(in) != 0 || len(opened) != 0 {
		t.Fatalf("inputs %d opened %v", len(in), opened)
	}
	// Only the other project allowlisted under a different name: still only its own folder.
	o.Projects = []Project{{Name: "other", Path: filepath.Join(filepath.Dir(w.allow), "missing")}}
	in, opened = collectAll(t, o)
	if len(in) != 0 || len(opened) != 0 {
		t.Fatalf("inputs %d opened %v", len(in), opened)
	}
}

func TestSessionWithForeignCwdIsDropped(t *testing.T) {
	w := newWorld(t)
	// Folder names collide (/a/b-c and /a/b/c encode the same): a session whose
	// records name another project is dropped whole.
	lines := session(w.allow)
	lines = append(lines, user(w.other, 7*time.Minute, "from elsewhere"))
	writeSession(t, w.root, w.allow, "33333333-cccc", lines)
	in, _ := collectAll(t, opts(w))
	if len(in) != 1 || in[0].SessionID != "11111111-aaaa" {
		t.Fatalf("inputs = %+v", in)
	}
}

func TestTrivialAndActiveSessionsAreSkipped(t *testing.T) {
	w := newWorld(t)
	writeSession(t, w.root, w.allow, "44444444-dddd", []string{
		user(w.allow, 0, "what time is it"), assistant(w.allow, time.Minute, text("No idea.")),
	})
	writeSession(t, w.root, w.allow, "55555555-eeee", []string{user(w.allow, 0, "hi"), user(w.allow, time.Minute, "hello"), user(w.allow, 2*time.Minute, "?")})
	o := opts(w)
	in, _ := collectAll(t, o)
	if len(in) != 1 {
		t.Fatalf("inputs = %d", len(in))
	}
	// A session that changed within the quiet period is still in progress.
	o.Now = func() time.Time { return t0.Add(10 * time.Minute) }
	if in, _ := collectAll(t, o); len(in) != 0 {
		t.Fatalf("active session captured: %d", len(in))
	}
}

func TestSymlinksAndSubfoldersAreNotFollowed(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.root, ProjectDir(w.allow))
	outside := writeSession(t, w.root, w.other, "66666666-ffff", session(w.allow))
	if err := os.Symlink(outside, filepath.Join(dir, "77777777-link.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "11111111-aaaa", "subagents"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "11111111-aaaa", "subagents", "agent-1.jsonl"), []byte(strings.Join(session(w.allow), "\n")), 0o644)
	in, opened := collectAll(t, opts(w))
	if len(in) != 1 {
		t.Fatalf("inputs = %d", len(in))
	}
	for _, p := range opened {
		if rel, _ := filepath.Rel(dir, p); strings.Contains(rel, "link") || strings.Contains(rel, "subagents") {
			t.Errorf("opened %s", p)
		}
	}

	// The project folder itself as a symlink is refused.
	w2 := newWorld(t)
	real := filepath.Join(w2.root, ProjectDir(w2.allow))
	moved := real + "-real"
	if err := os.Rename(real, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, real); err != nil {
		t.Fatal(err)
	}
	if in, _ := collectAll(t, opts(w2)); len(in) != 0 {
		t.Fatalf("followed a symlinked project folder: %d", len(in))
	}
}

func TestProjectDirMatchesClaudeCode(t *testing.T) {
	if got := ProjectDir("/Users/me/Desktop/personal/doot"); got != "-Users-me-Desktop-personal-doot" {
		t.Fatal(got)
	}
	if got := ProjectDir("/a/b.c_d e"); got != "-a-b-c-d-e" {
		t.Fatal(got)
	}
}

func TestLoadAllowlist(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "capture.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ps, err := LoadAllowlist(write("projects:\n  - name: doot\n    path: /Users/me/doot/\n"))
	if err != nil || len(ps) != 1 || ps[0].Path != "/Users/me/doot" || ps[0].Name != "doot" || ps[0].Summary != SummaryStructured {
		t.Fatalf("%v %+v", err, ps)
	}
	for name, body := range map[string]string{
		"relative":  "projects:\n  - name: a\n    path: work/a\n",
		"root":      "projects:\n  - name: a\n    path: /\n",
		"bad name":  "projects:\n  - name: A B\n    path: /x\n",
		"duplicate": "projects:\n  - name: a\n    path: /x\n  - name: b\n    path: /x\n",
		"unknown":   "projects:\n  - name: a\n    path: /x\n    everything: true\n",
		"summary":   "projects:\n  - name: a\n    path: /x\n    summary: always\n",
	} {
		if _, err := LoadAllowlist(write(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
