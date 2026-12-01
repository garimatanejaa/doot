package a2aserver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/agent"
)

// Acceptance check for task 18: an answer from a superseded note is labeled
// stale and names the newer note; a note past its review date is labeled too.
func TestStaleSourcesAreLabeled(t *testing.T) {
	updated := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	sources := []agent.Source{
		{Path: "old-plan.md", UpdatedAt: updated, Superseded: true, SupersededBy: "plan-v2.md"},
		{Path: "team.md", UpdatedAt: updated, ReviewBy: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)},
		{Path: "fresh.md", UpdatedAt: updated, ReviewBy: time.Now().AddDate(1, 0, 0)},
		{Path: "retired.md", UpdatedAt: updated, Superseded: true},
	}
	for name, mode := range map[string]string{"auto": "status", "approved": "decisions"} {
		t.Run(name, func(t *testing.T) {
			r := newExRig(t, modes)
			r.ag.ans = agent.Answer{Text: "The plan is June.", Sources: sources}
			var task *a2a.Task
			if name == "approved" {
				task = approve(t, r, mode, "q", "The plan is June.")
			} else {
				task = r.ask(t, r.client(t, knownToken), mode, "q")
			}
			label, _ := labelText(t, task)
			for _, want := range []string{
				"Stale: old-plan.md is superseded by plan-v2.md.",
				"Stale: team.md was due for review by 2026-06-01.",
				"Stale: retired.md is marked superseded.",
			} {
				if !strings.Contains(label, want) {
					t.Errorf("label lacks %q:\n%s", want, label)
				}
			}
			if strings.Contains(label, "Stale: fresh.md") {
				t.Errorf("fresh note labeled stale:\n%s", label)
			}
			m := labelMeta(t, task)
			if m["stale"] != true {
				t.Fatalf("metadata stale = %v", m["stale"])
			}
			byPath := map[string]map[string]any{}
			for _, s := range sourcesOf(t, m) {
				byPath[s["path"].(string)] = s
			}
			if s := byPath["old-plan.md"]; s["stale"] != true || s["superseded_by"] != "plan-v2.md" {
				t.Errorf("old-plan = %v", s)
			}
			if s := byPath["team.md"]; s["stale"] != true || s["review_by"] != "2026-06-01" {
				t.Errorf("team = %v", s)
			}
			if s := byPath["fresh.md"]; s["stale"] != false {
				t.Errorf("fresh = %v", s)
			}
		})
	}
}

func TestFreshAnswerIsNotStale(t *testing.T) {
	r := newExRig(t, modes)
	r.ag.ans = agent.Answer{Text: "ok", Sources: []agent.Source{{Path: "a.md", UpdatedAt: time.Now()}}}
	task := r.ask(t, r.client(t, knownToken), "status", "q")
	label, _ := labelText(t, task)
	if strings.Contains(label, "Stale") || labelMeta(t, task)["stale"] != false {
		t.Fatalf("label:\n%s", label)
	}
}
