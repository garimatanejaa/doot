package notes_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"doot/internal/notes"
)

func TestReadParsesStaleMarkers(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "old.md"), "---\nsuperseded_by: plans/v2.md\nreview_by: 2026-06-01\n---\nold plan\n")
	write(t, filepath.Join(dir, "gone.md"), "---\nsuperseded: true\n---\nx\n")
	write(t, filepath.Join(dir, "bad.md"), "---\nsuperseded_by: ../../etc/passwd\nreview_by: soon\n---\nx\n")
	write(t, filepath.Join(dir, "plain.md"), "superseded_by: x.md\n")
	r := notes.NewFSReader(map[string]string{"t": dir})
	ctx := context.Background()

	n, err := r.Read(ctx, "t", "old.md")
	if err != nil || !n.Superseded || n.SupersededBy != "plans/v2.md" || !n.ReviewBy.Equal(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", n, err)
	}
	if n, _ := r.Read(ctx, "t", "gone.md"); !n.Superseded || n.SupersededBy != "" {
		t.Fatalf("%+v", n)
	}
	// An escaping path is not named, but the note still counts as superseded; a bad date is ignored.
	if n, _ := r.Read(ctx, "t", "bad.md"); !n.Superseded || n.SupersededBy != "" || !n.ReviewBy.IsZero() {
		t.Fatalf("%+v", n)
	}
	if n, _ := r.Read(ctx, "t", "plain.md"); n.Superseded || !n.ReviewBy.IsZero() {
		t.Fatalf("%+v", n)
	}
}
