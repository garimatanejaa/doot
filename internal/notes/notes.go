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
}

// Reader reads notes from a topic folder. Read must reject paths that
// resolve outside the topic folder (.., absolute paths, escaping symlinks).
type Reader interface {
	List(ctx context.Context, topic string) ([]string, error)
	Read(ctx context.Context, topic, relPath string) (Note, error)
}
