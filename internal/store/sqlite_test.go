package store_test

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"doot/internal/store"
)

func open(t *testing.T) (*store.SQLite, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "doot.db")
	s, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestOpenCreatesPrivateFileAndMigratesIdempotently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doot.db")
	s, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("db file mode = %o, want owner-only", perm)
	}
	v1, err := s.SchemaVersion(context.Background())
	if err != nil || v1 < 1 {
		t.Fatalf("schema version = %d, %v", v1, err)
	}
	if _, err := s.AddCaller(context.Background(), "Alice", []string{"a"}, store.HashToken("t1")); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// Reopening runs the migrations again: same version, data intact.
	s2, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	v2, _ := s2.SchemaVersion(context.Background())
	if v2 != v1 {
		t.Fatalf("version changed on reopen: %d -> %d", v1, v2)
	}
	cs, err := s2.ListCallers(context.Background())
	if err != nil || len(cs) != 1 || cs[0].Name != "Alice" {
		t.Fatalf("callers after reopen = %+v, %v", cs, err)
	}
}

func TestAddListRevoke(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()

	a, err := s.AddCaller(ctx, "Alice", []string{"status", "decisions", "status"}, store.HashToken("tok-a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddCaller(ctx, "Bob", []string{"status"}, store.HashToken("tok-b"))
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == "" || a.ID == b.ID || a.CreatedAt.IsZero() || a.RevokedAt != nil {
		t.Fatalf("bad caller: %+v / %+v", a, b)
	}
	if !reflect.DeepEqual(a.Topics, []string{"decisions", "status"}) { // sorted, deduplicated
		t.Fatalf("topics = %v", a.Topics)
	}

	list, err := s.ListCallers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list[0].Name != "Alice" || list[1].Name != "Bob" {
		t.Fatalf("order = %s, %s", list[0].Name, list[1].Name)
	}

	if err := s.RevokeCaller(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeCaller(ctx, a.ID); err != nil { // idempotent
		t.Fatalf("second revoke: %v", err)
	}
	list, _ = s.ListCallers(ctx)
	if list[0].RevokedAt == nil || list[1].RevokedAt != nil {
		t.Fatalf("revocation state wrong: %+v", list)
	}
	first := *list[0].RevokedAt
	_ = s.RevokeCaller(ctx, a.ID)
	list, _ = s.ListCallers(ctx)
	if !list[0].RevokedAt.Equal(first) {
		t.Fatal("revoking again moved revoked_at")
	}

	if err := s.RevokeCaller(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoke unknown = %v, want ErrNotFound", err)
	}
}

func TestAddCallerValidation(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	good := store.HashToken("x")
	cases := map[string]struct {
		name   string
		topics []string
		hash   string
	}{
		"empty name":      {"", []string{"a"}, good},
		"blank name":      {"   ", []string{"a"}, good},
		"no topics":       {"A", nil, good},
		"empty topic":     {"A", []string{""}, good},
		"short hash":      {"A", []string{"a"}, "abc"},
		"non-hex hash":    {"A", []string{"a"}, strings.Repeat("z", 64)},
		"uppercase hash":  {"A", []string{"a"}, strings.ToUpper(good)},
		"raw token style": {"A", []string{"a"}, "tok-known-0123456789abcdefghijklmnop"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := s.AddCaller(ctx, c.name, c.topics, c.hash); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	if list, _ := s.ListCallers(ctx); len(list) != 0 {
		t.Fatalf("rejected adds left rows: %+v", list)
	}
	// Duplicate hash is refused.
	if _, err := s.AddCaller(ctx, "A", []string{"a"}, good); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddCaller(ctx, "B", []string{"a"}, good); err == nil {
		t.Fatal("duplicate token hash accepted")
	}
}

func TestCallerByTokenHash(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	added, _ := s.AddCaller(ctx, "Alice", []string{"status", "decisions"}, store.HashToken("tok-a"))
	_, _ = s.AddCaller(ctx, "Bob", []string{"status"}, store.HashToken("tok-b"))

	got, err := s.CallerByTokenHash(ctx, store.HashToken("tok-a"))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != added.ID || got.Name != "Alice" || !reflect.DeepEqual(got.Topics, []string{"decisions", "status"}) {
		t.Fatalf("got %+v", got)
	}

	for _, h := range []string{store.HashToken("tok-zzz"), "", "short", store.HashToken("tok-a")[:63], store.HashToken("tok-a") + "0"} {
		if _, err := s.CallerByTokenHash(ctx, h); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("hash %q: err = %v, want ErrNotFound", h, err)
		}
	}

	// A revoked caller is still returned, with RevokedAt set, so the server can refuse it.
	_ = s.RevokeCaller(ctx, added.ID)
	got, err = s.CallerByTokenHash(ctx, store.HashToken("tok-a"))
	if err != nil || got.RevokedAt == nil {
		t.Fatalf("revoked lookup = %+v, %v", got, err)
	}
}

// Rule 6: the token itself is never written to disk, only its hash.
func TestTokenNeverStoredInPlainText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doot.db")
	s, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := store.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddCaller(context.Background(), "Alice", []string{"a"}, store.HashToken(tok)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	files, _ := filepath.Glob(path + "*") // db plus any -wal / -journal / -shm
	var sawHash bool
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), tok) {
			t.Fatalf("raw token found in %s", f)
		}
		if strings.Contains(string(raw), store.HashToken(tok)) {
			sawHash = true
		}
	}
	if !sawHash {
		t.Fatal("hash not found on disk; test is not looking at the right files")
	}
}

func TestNewToken(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		tok, err := store.NewToken()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		if err != nil || len(raw) != 32 {
			t.Fatalf("token %q is not 32 bytes of base64url: len=%d err=%v", tok, len(raw), err)
		}
		if seen[tok] {
			t.Fatal("duplicate token")
		}
		seen[tok] = true
	}
}

func TestCallerByID(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a, _ := s.AddCaller(ctx, "Alice", []string{"status", "decisions"}, store.HashToken("tok-a"))

	got, err := s.CallerByID(ctx, a.ID)
	if err != nil || got.Name != "Alice" || !reflect.DeepEqual(got.Topics, []string{"decisions", "status"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, id := range []string{"", "nope", a.ID + "x", strings.ToUpper(a.ID)} {
		if _, err := s.CallerByID(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("id %q: err = %v, want ErrNotFound", id, err)
		}
	}
	_ = s.RevokeCaller(ctx, a.ID)
	got, err = s.CallerByID(ctx, a.ID)
	if err != nil || got.RevokedAt == nil {
		t.Fatalf("revoked lookup = %+v, %v", got, err)
	}
}
