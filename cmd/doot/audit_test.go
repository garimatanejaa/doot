package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"doot/internal/store"
)

// seedAudit fills a database with two requests and returns the caller's token.
func seedAudit(t *testing.T, c cliEnv) (token string) {
	t.Helper()
	ctx := context.Background()
	s := c.store(t)
	token, _ = store.NewToken()
	caller, err := s.AddCaller(ctx, "Bob Colleague", []string{"status"}, store.HashToken(token))
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, question string) {
		if err := s.RecordRequest(ctx, store.Request{ID: id, CallerID: caller.ID, Topic: "status", Question: question}); err != nil {
			t.Fatal(err)
		}
	}
	mk("r1", "How is the project?\nSecond line, with \"quotes\"")
	_ = s.Apply(ctx, "r1", store.EventModeDecided, `{"mode":"auto"}`, func(r *store.Request) { r.Mode, r.State = "auto", store.StateWorking })
	_ = s.Apply(ctx, "r1", store.EventDrafted, `{"grounded":true}`, func(r *store.Request) {
		r.DraftText = "=HYPERLINK(\"http://evil\",\"click\")"
		r.DraftSources = []store.Source{{Path: "a.md", UpdatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)}}
	})
	_ = s.Apply(ctx, "r1", store.EventDelivered, `{"state":"completed"}`, func(r *store.Request) {
		r.State, r.FinalText = store.StateCompleted, "+cmd|' /C calc'!A0"
	})
	time.Sleep(10 * time.Millisecond)
	mk("r2", "-2+3 and @SUM(1)")
	return token
}

func TestAuditExportJSON(t *testing.T) {
	c := newCLIEnv(t)
	token := seedAudit(t, c)
	out, errOut, err := c.do(t, "audit", "export")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d:\n%s", len(lines), out)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, lines[0])
	}
	for k, want := range map[string]any{
		"id": "r1", "caller_name": "Bob Colleague", "topic": "status", "mode": "auto", "state": "completed",
		"question": "How is the project?\nSecond line, with \"quotes\"", "final_text": "+cmd|' /C calc'!A0",
	} {
		if first[k] != want {
			t.Errorf("%s = %#v, want %#v", k, first[k], want)
		}
	}
	evs, _ := first["events"].([]any)
	var names []string
	for _, e := range evs {
		names = append(names, e.(map[string]any)["event"].(string))
	}
	if strings.Join(names, ",") != "received,mode_decided,drafted,delivered" {
		t.Fatalf("events = %v", names)
	}
	if srcs, _ := first["draft_sources"].([]any); len(srcs) != 1 {
		t.Fatalf("draft_sources = %v", first["draft_sources"])
	}
	// JSON is exported as it is; no spreadsheet escaping.
	if first["draft_text"] != "=HYPERLINK(\"http://evil\",\"click\")" {
		t.Fatalf("draft_text = %v", first["draft_text"])
	}
	// The export never carries a token or its hash.
	for _, bad := range []string{token, store.HashToken(token), "token_hash", "TokenHash"} {
		if strings.Contains(out, bad) {
			t.Fatalf("export contains %q", bad)
		}
	}
	if !strings.Contains(errOut, "questions and answers") {
		t.Fatalf("no notice about the contents on stderr: %q", errOut)
	}
	if strings.Contains(out, "questions and answers") {
		t.Fatal("the notice must not pollute the export itself")
	}
}

func TestAuditExportCSV(t *testing.T) {
	c := newCLIEnv(t)
	token := seedAudit(t, c)
	out, _, err := c.do(t, "audit", "export", "--format", "csv")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatalf("not CSV: %v\n%s", err, out)
	}
	if len(rows) != 1+4+1 { // header, r1's four events, r2's one
		t.Fatalf("rows = %d:\n%s", len(rows), out)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	for _, h := range []string{"request_id", "caller_name", "topic", "mode", "state", "question", "draft_text", "final_text", "event_at", "event", "event_detail"} {
		if _, ok := col[h]; !ok {
			t.Fatalf("missing column %q in %v", h, rows[0])
		}
	}
	if rows[1][col["event"]] != "received" || rows[4][col["event"]] != "delivered" || rows[5][col["request_id"]] != "r2" {
		t.Fatalf("rows = %v", rows)
	}
	// Quotes and newlines survive a CSV round trip.
	if rows[1][col["question"]] != "How is the project?\nSecond line, with \"quotes\"" {
		t.Fatalf("question = %q", rows[1][col["question"]])
	}
	// Spreadsheet formulas are defused: no cell starts with = + - or @.
	for _, r := range rows[1:] {
		for _, cell := range r {
			if cell != "" && strings.ContainsAny(cell[:1], "=+-@\t\r") {
				t.Errorf("cell %q could run as a formula", cell)
			}
		}
	}
	if got := rows[1][col["draft_text"]]; !strings.Contains(got, "HYPERLINK") || got[0] != '\'' {
		t.Errorf("draft_text = %q", got)
	}
	for _, bad := range []string{token, store.HashToken(token)} {
		if strings.Contains(out, bad) {
			t.Fatalf("export contains %q", bad)
		}
	}
}

func TestAuditExportFilters(t *testing.T) {
	c := newCLIEnv(t)
	seedAudit(t, c)
	count := func(args ...string) int {
		t.Helper()
		out, _, err := c.do(t, append([]string{"audit", "export"}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return len(strings.Fields(strings.ReplaceAll(strings.TrimSpace(out), "\n", " ")))*0 + strings.Count(out, "\n")
	}
	if n := count("--request", "r2"); n != 1 {
		t.Errorf("--request r2 = %d lines", n)
	}
	if n := count("--request", "nope"); n != 0 {
		t.Errorf("--request nope = %d lines", n)
	}
	if n := count("--since", "2000-01-01"); n != 2 {
		t.Errorf("--since 2000-01-01 = %d lines", n)
	}
	if n := count("--since", "2999-01-01"); n != 0 {
		t.Errorf("--since 2999-01-01 = %d lines", n)
	}
	if n := count("--since", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)); n != 2 {
		t.Errorf("--since RFC3339 = %d lines", n)
	}
}

func TestAuditExportRejectsBadInput(t *testing.T) {
	for name, args := range map[string][]string{
		"no subcommand":  {"audit"},
		"unknown sub":    {"audit", "delete"},
		"bad format":     {"audit", "export", "--format", "xml"},
		"bad since":      {"audit", "export", "--since", "yesterday"},
		"extra argument": {"audit", "export", "stray"},
		"unknown flag":   {"audit", "export", "--purge"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCLIEnv(t)
			seedAudit(t, c)
			out, _, err := c.do(t, args...)
			if err == nil {
				t.Fatalf("accepted; output:\n%s", out)
			}
			if out != "" {
				t.Fatalf("output despite an error: %q", out)
			}
		})
	}
}

// Exporting is a read: it must not change the trail.
func TestAuditExportDoesNotChangeAnything(t *testing.T) {
	c := newCLIEnv(t)
	seedAudit(t, c)
	before, _ := c.store(t).Export(context.Background(), store.ExportFilter{})
	for i := 0; i < 2; i++ {
		if _, _, err := c.do(t, "audit", "export"); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := c.store(t).Export(context.Background(), store.ExportFilter{})
	var a, b bytes.Buffer
	_ = json.NewEncoder(&a).Encode(before)
	_ = json.NewEncoder(&b).Encode(after)
	if a.String() != b.String() {
		t.Fatal("export changed the database")
	}
}
