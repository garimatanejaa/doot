package capture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reviewWorld(t *testing.T) (review, notes, rel string) {
	t.Helper()
	review, notes = filepath.Join(t.TempDir(), "review"), filepath.Join(t.TempDir(), "sessions")
	c, err := BuildCard(context.Background(), rawInput(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := WriteCard(review, c)
	if err != nil {
		t.Fatal(err)
	}
	rel, _ = filepath.Rel(review, p)
	return review, notes, rel
}

var approvedAt = time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC)

func TestListDrafts(t *testing.T) {
	review, _, rel := reviewWorld(t)
	ds, err := ListDrafts(review)
	if err != nil || len(ds) != 1 || ds[0].File != filepath.ToSlash(rel) || ds[0].Project != "doot" || ds[0].Date != "2026-11-30" {
		t.Fatalf("%v %+v", err, ds)
	}
}

func TestApprovePublishesAndLeavesAMarker(t *testing.T) {
	review, notes, rel := reviewWorld(t)
	// The owner edits the draft, and pastes a token by accident.
	p := filepath.Join(review, rel)
	b, _ := os.ReadFile(p)
	edited := strings.Replace(string(b), "_Not extracted (structured card). Add them in review._", "- Fail closed.\n- token "+plantedKey, 1)
	if err := os.WriteFile(p, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := Approve(review, rel, notes, approvedAt)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(notes, "doot", filepath.Base(rel)); out != want {
		t.Fatalf("published to %s, want %s", out, want)
	}
	pub, _ := os.ReadFile(out)
	s := string(pub)
	fm := parseFrontMatter(t, s)
	if fm["status"] != "approved" || fm["approved_at"] != "2026-12-02T09:30:00Z" || fm["project"] != "doot" {
		t.Fatalf("front matter = %v", fm)
	}
	if !strings.Contains(s, "- Fail closed.") || strings.Contains(s, plantedKey) || !strings.Contains(s, "[redacted:github_token]") {
		t.Fatalf("published:\n%s", s)
	}
	if strings.Contains(s, "Draft: not reviewed by the owner") || !strings.Contains(s, "Reviewed and approved by the owner on 2026-12-02") {
		t.Fatalf("footer not updated:\n%s", s)
	}
	// The draft is gone from review; a marker stops capture writing it again.
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("draft still in review")
	}
	c, _ := BuildCard(context.Background(), rawInput(), nil)
	if _, err := WriteCard(review, c); !errors.Is(err, ErrCardExists) {
		t.Fatalf("draft recreated after publish: %v", err)
	}
	if ds, _ := ListDrafts(review); len(ds) != 0 {
		t.Fatalf("drafts = %+v", ds)
	}
	// Approving again, or over an existing published card, fails.
	if _, err := Approve(review, rel, notes, approvedAt); err == nil {
		t.Fatal("approved twice")
	}
}

func TestRejectLeavesOnlyAMarker(t *testing.T) {
	review, notes, rel := reviewWorld(t)
	if err := Reject(review, rel); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(review, rel)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected draft kept")
	}
	if _, err := os.Stat(notes); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reject touched the notes")
	}
	c, _ := BuildCard(context.Background(), rawInput(), nil)
	if _, err := WriteCard(review, c); !errors.Is(err, ErrCardExists) {
		t.Fatalf("draft recreated after reject: %v", err)
	}
}

func TestApproveRefusesWhatIsNotADraftCard(t *testing.T) {
	review, notes, rel := reviewWorld(t)
	for name, path := range map[string]string{
		"escape":    "../x.md",
		"absolute":  "/etc/passwd",
		"not md":    "doot/x.txt",
		"no folder": filepath.Base(rel),
	} {
		if _, err := Approve(review, path, notes, approvedAt); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Not a session card, or not a draft, or front matter disagreeing with its place.
	for name, body := range map[string]string{
		"plain":         "# hi\n",
		"approved":      "---\nproject: doot\nsession: s1\nsource: claude-code-session\nstatus: approved\n---\nx\n",
		"other project": "---\nproject: other\nsession: s1\nsource: claude-code-session\nstatus: draft\n---\nx\n",
		"other session": "---\nproject: doot\nsession: s2\nsource: claude-code-session\nstatus: draft\n---\nx\n",
	} {
		p := filepath.Join(review, "doot", "2026-11-30-s1.md")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Approve(review, "doot/2026-11-30-s1.md", notes, approvedAt); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The notes folder may not be the review folder or inside it.
	if _, err := Approve(review, rel, filepath.Join(review, "published"), approvedAt); err == nil {
		t.Error("published inside the review folder")
	}
	// A symlinked draft is refused.
	target := filepath.Join(t.TempDir(), "outside.md")
	b, _ := os.ReadFile(filepath.Join(review, rel))
	_ = os.WriteFile(target, b, 0o600)
	_ = os.Remove(filepath.Join(review, rel))
	if err := os.Symlink(target, filepath.Join(review, rel)); err != nil {
		t.Fatal(err)
	}
	if _, err := Approve(review, rel, notes, approvedAt); err == nil {
		t.Error("symlink accepted")
	}
}
