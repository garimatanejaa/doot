package notes_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"doot/internal/notes"
)

func newReader(t *testing.T) (notes.Reader, fixture) {
	t.Helper()
	f := newFixture(t)
	// Size the big file per MaxReadBytes: exactly at the limit is readable, one over is not.
	write(t, filepath.Join(f.topic, "big.md"), strings.Repeat("x", notes.MaxReadBytes+1))
	write(t, filepath.Join(f.topic, "limit.md"), strings.Repeat("y", notes.MaxReadBytes))
	return notes.NewFSReader(map[string]string{"t": f.topic}), f
}

// assertNoLeak fails if the error text exposes an absolute path or outside content.
func assertNoLeak(t *testing.T, err error, f fixture) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	msg := err.Error()
	for _, bad := range []string{f.root, f.topic, os.TempDir(), secretText, "/private", "/var/", "/tmp/"} {
		if bad != "" && strings.Contains(msg, bad) {
			t.Fatalf("error leaks %q: %q", bad, msg)
		}
	}
}

func TestReadHappyPath(t *testing.T) {
	r, _ := newReader(t)
	n, err := r.Read(context.Background(), "t", "a.md")
	if err != nil {
		t.Fatal(err)
	}
	if n.Body != "alpha note" || n.Path != "a.md" {
		t.Fatalf("got %+v", n)
	}
	if n.UpdatedAt.IsZero() {
		t.Fatal("UpdatedAt not set")
	}
	n, err = r.Read(context.Background(), "t", "sub/b.txt")
	if err != nil || n.Body != "bravo note" || n.Path != "sub/b.txt" {
		t.Fatalf("got %+v, %v", n, err)
	}
}

func TestReadAllowsExtensionsCaseInsensitively(t *testing.T) {
	r, _ := newReader(t)
	if n, err := r.Read(context.Background(), "t", "UPPER.MD"); err != nil || n.Body != "upper ext note" {
		t.Fatalf("got %+v, %v", n, err)
	}
}

func TestReadRejectsEscapingPaths(t *testing.T) {
	r, f := newReader(t)
	cases := map[string]string{
		"dotdot":              "../secret.txt",
		"nested dotdot":       "sub/../../secret.txt",
		"dotdot into sibling": "../topic-evil/x.md",
		"absolute":            filepath.Join(f.root, "secret.txt"),
		"absolute outside":    "/etc/passwd",
		"empty":               "",
		"dot":                 ".",
		"symlink to file":     "link-out.txt",
		"via symlinked dir":   "dirlink/o.md",
		"null byte":           "a.md\x00.txt",
		"null byte mid":       "a\x00.md",
		"directory":           "sub",
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			n, err := r.Read(context.Background(), "t", p)
			if err == nil {
				t.Fatalf("expected error, got %+v", n)
			}
			if n.Body != "" {
				t.Fatalf("body returned on error: %q", n.Body)
			}
			assertNoLeak(t, err, f)
		})
	}
}

func TestReadSymlinkInsideFolderAllowed(t *testing.T) {
	r, _ := newReader(t)
	n, err := r.Read(context.Background(), "t", "link-in.md")
	if err != nil {
		t.Fatal(err)
	}
	// Content comes from the resolved, checked target.
	if n.Body != "alpha note" {
		t.Fatalf("got %q", n.Body)
	}
}

func TestReadRejectsHiddenFilesAndFolders(t *testing.T) {
	r, f := newReader(t)
	for _, p := range []string{".hidden.md", ".git/config.md", "sub/.inner.md", "./.hidden.md"} {
		t.Run(p, func(t *testing.T) {
			_, err := r.Read(context.Background(), "t", p)
			assertNoLeak(t, err, f)
		})
	}
}

// A visible symlink must not launder a hidden or disallowed target: the resolved path is checked too.
func TestReadChecksResolvedTarget(t *testing.T) {
	r, f := newReader(t)
	for _, p := range []string{"link-hidden.md", "link-go.md"} {
		t.Run(p, func(t *testing.T) {
			n, err := r.Read(context.Background(), "t", p)
			if err == nil {
				t.Fatalf("expected error, got %+v", n)
			}
			assertNoLeak(t, err, f)
		})
	}
}

func TestReadRejectsOtherExtensions(t *testing.T) {
	r, f := newReader(t)
	for _, p := range []string{"c.go", "noext"} {
		t.Run(p, func(t *testing.T) {
			_, err := r.Read(context.Background(), "t", p)
			assertNoLeak(t, err, f)
		})
	}
}

func TestReadSizeCap(t *testing.T) {
	r, f := newReader(t)
	if notes.MaxReadBytes <= 0 {
		t.Fatal("MaxReadBytes must be positive")
	}
	n, err := r.Read(context.Background(), "t", "limit.md")
	if err != nil || len(n.Body) != notes.MaxReadBytes {
		t.Fatalf("at-limit read: len=%d err=%v", len(n.Body), err)
	}
	n, err = r.Read(context.Background(), "t", "big.md")
	if !errors.Is(err, notes.ErrTooLarge) {
		t.Fatalf("want ErrTooLarge, got %v", err)
	}
	if n.Body != "" {
		t.Fatal("partial body returned for oversized file")
	}
	assertNoLeak(t, err, f)
}

func TestReadUnknownTopicDenied(t *testing.T) {
	r, f := newReader(t)
	for _, topic := range []string{"nope", "", "t\x00", "../t", "T"} {
		_, err := r.Read(context.Background(), topic, "a.md")
		if !errors.Is(err, notes.ErrDenied) {
			t.Fatalf("topic %q: want ErrDenied, got %v", topic, err)
		}
		assertNoLeak(t, err, f)
		if _, err := r.List(context.Background(), topic); !errors.Is(err, notes.ErrDenied) {
			t.Fatalf("List topic %q: want ErrDenied, got %v", topic, err)
		}
	}
}

// Existing and non-existing out-of-folder targets must be indistinguishable.
func TestReadOutsideErrorsDoNotRevealExistence(t *testing.T) {
	r, _ := newReader(t)
	_, e1 := r.Read(context.Background(), "t", "../secret.txt")
	_, e2 := r.Read(context.Background(), "t", "../does-not-exist.txt")
	if e1 == nil || e2 == nil || e1.Error() != e2.Error() {
		t.Fatalf("distinguishable: %v vs %v", e1, e2)
	}
}

func TestReadMissingInsideFolder(t *testing.T) {
	r, f := newReader(t)
	_, err := r.Read(context.Background(), "t", "missing.md")
	if !errors.Is(err, notes.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	assertNoLeak(t, err, f)
}

func TestReadHonoursCancelledContext(t *testing.T) {
	r, _ := newReader(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Read(ctx, "t", "a.md"); err == nil {
		t.Fatal("expected error for cancelled context")
	}
}

func TestListRecursiveGuarded(t *testing.T) {
	r, _ := newReader(t)
	got, err := r.List(context.Background(), "t")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"UPPER.MD", "a.md", "big.md", "limit.md", "link-in.md", "sub/b.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestListOmitsUnsafeEntries(t *testing.T) {
	r, _ := newReader(t)
	got, err := r.List(context.Background(), "t")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		switch {
		case strings.HasPrefix(p, "."), strings.Contains(p, "/."):
			t.Errorf("hidden entry listed: %s", p)
		case strings.Contains(p, "dirlink"), p == "link-out.txt":
			t.Errorf("escaping symlink listed: %s", p)
		case p == "link-hidden.md", p == "link-go.md":
			t.Errorf("symlink to disallowed target listed: %s", p)
		case p == "c.go", p == "noext":
			t.Errorf("disallowed extension listed: %s", p)
		case filepath.IsAbs(p), strings.Contains(p, "\\"):
			t.Errorf("not a clean relative slash path: %s", p)
		}
	}
}

func TestListMissingTopicFolderErrorHasNoPath(t *testing.T) {
	f := newFixture(t)
	r := notes.NewFSReader(map[string]string{"gone": filepath.Join(f.root, "no-such-folder")})
	_, err := r.List(context.Background(), "gone")
	assertNoLeak(t, err, f)
	_, err = r.Read(context.Background(), "gone", "a.md")
	assertNoLeak(t, err, f)
}
