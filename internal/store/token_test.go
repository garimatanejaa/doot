package store_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"doot/internal/store"
)

func TestHashToken(t *testing.T) {
	const tok = "tok-abc-123"
	h := store.HashToken(tok)
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(h) {
		t.Fatalf("hash = %q, want 64 hex chars", h)
	}
	if strings.Contains(h, tok) {
		t.Fatal("hash contains the token")
	}
	if h != store.HashToken(tok) {
		t.Fatal("hash is not deterministic")
	}
	if h == store.HashToken(tok+"x") || h == store.HashToken("") {
		t.Fatal("hash collides across inputs")
	}
}

func TestErrNotFoundIsComparable(t *testing.T) {
	if !errors.Is(store.ErrNotFound, store.ErrNotFound) {
		t.Fatal("ErrNotFound must be a sentinel")
	}
}
