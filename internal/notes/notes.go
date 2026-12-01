// Package notes exposes the shareable notes folder read-only.
// NewFSReader is the on-disk Reader; NewServer wraps any Reader as a read-only MCP server.
package notes

import (
	"context"
	"time"
)

// Note is one file from a topic folder.
type Note struct {
	Path      string
	Body      string
	UpdatedAt time.Time
	// Stale markers from the note's front matter (task 18):
	//   superseded_by: newer.md   (relative to the topic folder)
	//   superseded: true          (replaced, no newer note named)
	//   review_by: 2026-06-01     (past this date the note is stale)
	Superseded   bool
	SupersededBy string    // empty if not given or not a valid path in the topic
	ReviewBy     time.Time // zero if not given or not a valid date
}

// Reader reads notes from a topic folder. Read must reject paths that
// resolve outside the topic folder (.., absolute paths, escaping symlinks).
type Reader interface {
	List(ctx context.Context, topic string) ([]string, error)
	Read(ctx context.Context, topic, relPath string) (Note, error)
}
