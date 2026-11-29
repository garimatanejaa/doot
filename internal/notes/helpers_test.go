package notes_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const secretText = "TOP-SECRET-OUTSIDE-CONTENT"

// fixture is a temp tree:
//
//	root/secret.txt          outside the topic folder
//	root/outdir/o.md         outside the topic folder
//	root/topic-evil/x.md     sibling whose name shares the topic prefix
//	root/topic/...           the topic folder
type fixture struct {
	root  string
	topic string // absolute path of the topic folder
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	// EvalSymlinks so test-side comparisons are not fooled by /var -> /private/var on macOS.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{root: root, topic: filepath.Join(root, "topic")}

	write(t, filepath.Join(root, "secret.txt"), secretText)
	write(t, filepath.Join(root, "outdir", "o.md"), secretText)
	write(t, filepath.Join(root, "topic-evil", "x.md"), secretText)

	write(t, filepath.Join(f.topic, "a.md"), "alpha note")
	write(t, filepath.Join(f.topic, "sub", "b.txt"), "bravo note")
	write(t, filepath.Join(f.topic, "UPPER.MD"), "upper ext note")
	write(t, filepath.Join(f.topic, "c.go"), "package c")
	write(t, filepath.Join(f.topic, "noext"), "no extension")
	write(t, filepath.Join(f.topic, ".hidden.md"), "hidden file")
	write(t, filepath.Join(f.topic, ".git", "config.md"), "hidden dir")
	write(t, filepath.Join(f.topic, "sub", ".inner.md"), "hidden nested file")
	write(t, filepath.Join(f.topic, "big.md"), strings.Repeat("x", 0)) // sized per test

	// Symlinks.
	symlink(t, filepath.Join(root, "secret.txt"), filepath.Join(f.topic, "link-out.txt"))
	symlink(t, filepath.Join(root, "outdir"), filepath.Join(f.topic, "dirlink"))
	symlink(t, "a.md", filepath.Join(f.topic, "link-in.md"))
	symlink(t, ".hidden.md", filepath.Join(f.topic, "link-hidden.md"))
	symlink(t, "c.go", filepath.Join(f.topic, "link-go.md"))
	return f
}
