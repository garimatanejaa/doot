package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"doot/internal/store"
)

func TestKeyCallersAndNonces(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	key := strings.Repeat("A", 43) + "="
	c, err := s.AddKeyCaller(ctx, "Sam", []string{"status"}, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.CallerByID(ctx, c.ID)
	if err != nil || got.PublicKey != key || len(got.Topics) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.AddKeyCaller(ctx, "Twin", []string{"status"}, key); err == nil {
		t.Fatal("same key twice")
	}
	if _, err := s.AddKeyCaller(ctx, "Bad", []string{"status"}, "short"); err == nil {
		t.Fatal("bad key accepted")
	}
	// Token callers have no key.
	tc, _ := s.AddCaller(ctx, "Tok", []string{"status"}, store.HashToken("tok-0123456789"))
	if got, _ := s.CallerByID(ctx, tc.ID); got.PublicKey != "" {
		t.Fatalf("token caller has key %q", got.PublicKey)
	}

	exp := time.Now().Add(10 * time.Minute)
	if err := s.UseNonce(ctx, c.ID, "nonce-1", exp); err != nil {
		t.Fatal(err)
	}
	if err := s.UseNonce(ctx, c.ID, "nonce-1", exp); !errors.Is(err, store.ErrReplay) {
		t.Fatalf("replay: %v", err)
	}
	if err := s.UseNonce(ctx, tc.ID, "nonce-1", exp); err != nil {
		t.Fatalf("other caller same nonce: %v", err)
	}
	// Expired nonces are cleared, so the table does not grow without bound.
	if err := s.UseNonce(ctx, c.ID, "old", time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.UseNonce(ctx, c.ID, "old", exp); err != nil {
		t.Fatalf("expired nonce not cleared: %v", err)
	}
}
