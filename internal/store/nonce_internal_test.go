package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Times that differ only in trailing zeros must still compare as times.
func TestNonceExpiryComparesTimesNotText(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.AddKeyCaller(ctx, "Sam", []string{"status"}, strings.Repeat("A", 43)+"=")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 3, 10, 0, 5, 0, time.UTC)
	expires := base.Add(123 * time.Millisecond) // "...05.123Z"
	if err := s.useNonceAt(ctx, c.ID, "n1", expires, base); err != nil {
		t.Fatal(err)
	}
	// "now" is 120ms in ("...05.12Z"), before expiry: still a replay.
	if err := s.useNonceAt(ctx, c.ID, "n1", expires, base.Add(120*time.Millisecond)); !errors.Is(err, ErrReplay) {
		t.Fatalf("nonce dropped early: %v", err)
	}
	// After expiry it is cleared.
	if err := s.useNonceAt(ctx, c.ID, "n1", expires, base.Add(124*time.Millisecond)); err != nil {
		t.Fatalf("expired nonce kept: %v", err)
	}
}
