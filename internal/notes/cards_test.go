package notes_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"doot/internal/notes"
)

const (
	draftCard    = "---\nproject: doot\nsource: claude-code-session\nstatus: draft\n---\n\n# Draft\nUNREVIEWED CONTENT\n"
	approvedCard = "---\nproject: doot\nsource: claude-code-session\nstatus: approved\napproved_at: \"2026-12-02T10:00:00Z\"\n---\n\n# Approved\n"
)

// Acceptance check for task 17: an unapproved session card is never visible
// to a caller, even if it lands in the notes folder by mistake.
func TestUnapprovedSessionCardsAreHidden(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"doot/draft.md":        draftCard,
		"doot/approved.md":     approvedCard,
		"doot/nostatus.md":     "---\nsource: claude-code-session\n---\nx\n",
		"doot/rejected.md":     "---\nsource: claude-code-session\nstatus: rejected\n---\nx\n",
		"doot/crlf.md":         "---\r\nsource: claude-code-session\r\nstatus: draft\r\n---\r\nx\r\n",
		"doot/bom.md":          "\ufeff---\nsource: claude-code-session\nstatus: draft\n---\nx\n",
		"doot/broken.md":       "---\nsource: claude-code-session\nstatus: [draft\n---\nx\n",
		"doot/unclosed.md":     "---\nsource: claude-code-session\nstatus: approved\n",
		"plain.md":             "# Ordinary note\nstatus: draft is just text here\n",
		"other-frontmatter.md": "---\ntitle: Roadmap\nstatus: draft\n---\nroadmap\n",
	}
	for p, body := range cases {
		write(t, filepath.Join(dir, filepath.FromSlash(p)), body)
	}
	symlink(t, filepath.Join(dir, "doot", "draft.md"), filepath.Join(dir, "link-to-draft.md"))

	r := notes.NewFSReader(map[string]string{"sessions": dir})
	ctx := context.Background()
	list, err := r.List(ctx, "sessions")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"doot/approved.md", "other-frontmatter.md", "plain.md"}
	if !slices.Equal(list, want) {
		t.Fatalf("list = %v, want %v", list, want)
	}
	for _, p := range []string{"doot/draft.md", "doot/nostatus.md", "doot/rejected.md", "doot/crlf.md", "doot/bom.md",
		"doot/broken.md", "doot/unclosed.md", "link-to-draft.md"} {
		if n, err := r.Read(ctx, "sessions", p); !errors.Is(err, notes.ErrNotFound) {
			t.Errorf("%s: read %q, err %v", p, n.Body, err)
		}
	}
	for _, p := range want {
		if _, err := r.Read(ctx, "sessions", p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// A card that was edited by hand and is no longer tidy is still a card.
func TestUntidySessionCardsAreHidden(t *testing.T) {
	dir := t.TempDir()
	approvedLoose := strings.Replace(approvedCard, "---\n", "\n---\n", 1)
	for p, body := range map[string]string{
		"blank-line-first.md":   "\n" + draftCard,
		"space-after-dashes.md": strings.Replace(draftCard, "---\n", "--- \n", 1),
		"capital-key.md":        strings.Replace(draftCard, "source:", "Source:", 1),
		"quoted.md":             "\n---\n\"source\": \"claude-code-session\"\nstatus: draft\n---\nx\n",
		"no-dashes.md":          strings.TrimPrefix(draftCard, "---\n"),
		"approved-loose.md":     approvedLoose, // cannot be read, so it cannot count as approved
		"ok.md":                 approvedCard,
		"about-cards.md":        "# How cards work\nEach card names its source, claude-code-session, at the top.\n",
	} {
		write(t, filepath.Join(dir, p), body)
	}
	r := notes.NewFSReader(map[string]string{"sessions": dir})
	list, err := r.List(context.Background(), "sessions")
	if want := []string{"about-cards.md", "ok.md"}; err != nil || !slices.Equal(list, want) {
		t.Fatalf("list = %v, %v; want %v", list, err, want)
	}
	if n, err := r.Read(context.Background(), "sessions", "blank-line-first.md"); !errors.Is(err, notes.ErrNotFound) {
		t.Fatalf("read %q, err %v", n.Body, err)
	}
}
