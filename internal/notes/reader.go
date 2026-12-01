package notes

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// MaxReadBytes is the largest note Read will return. Bigger files fail with
// ErrTooLarge instead of being truncated, so the agent never sees half a note.
const MaxReadBytes = 256 << 10 // 256 KiB

// Errors returned by the reader. They never carry file system paths, so they
// are safe to show to a caller. Hard rule 2: out-of-folder access is denied
// with one generic error whether or not the target exists.
var (
	ErrDenied   = errors.New("notes: access denied")
	ErrNotFound = errors.New("notes: not found")
	ErrTooLarge = errors.New("notes: note too large")
)

// fsReader serves notes from topic folders on disk, read-only.
type fsReader struct {
	topics map[string]string // topic -> folder
}

// NewFSReader returns a Reader over topic->folder. Only listed topics are
// reachable (default deny). The map is copied.
func NewFSReader(topics map[string]string) Reader {
	cp := make(map[string]string, len(topics))
	for k, v := range topics {
		cp[k] = v
	}
	return &fsReader{topics: cp}
}

// root returns the symlink-resolved topic folder.
func (r *fsReader) root(topic string) (string, error) {
	folder, ok := r.topics[topic]
	if !ok {
		return "", ErrDenied
	}
	resolved, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", ErrNotFound
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", ErrNotFound
	}
	return abs, nil
}

// cleanRel validates a caller-supplied relative path purely lexically and
// returns it in clean slash form. It touches no files, so its verdict cannot
// depend on what exists outside the folder.
func cleanRel(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) || strings.ContainsRune(p, '\\') ||
		strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return "", ErrDenied
	}
	var keep []string
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "" || seg == ".":
			continue
		case seg == "..", strings.HasPrefix(seg, "."):
			return "", ErrDenied // traversal or hidden file/folder
		}
		keep = append(keep, seg)
	}
	if len(keep) == 0 {
		return "", ErrDenied
	}
	rel := path.Join(keep...)
	if !allowedExt(rel) {
		return "", ErrDenied
	}
	return rel, nil
}

func allowedExt(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".txt":
		return true
	}
	return false
}

// within reports whether resolved is strictly inside root (separator-aware, so
// /a/notes-evil is not inside /a/notes).
func within(root, resolved string) bool {
	return strings.HasPrefix(resolved, root+string(filepath.Separator))
}

// resolve returns the slash-relative path, inside root, of the file that rel
// finally points to after following symlinks. The resolved target must itself
// be a visible .md/.txt file inside root.
func resolve(root, rel string) (string, error) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", missingOrDenied(root, full)
		}
		return "", ErrDenied
	}
	if !within(root, resolved) {
		return "", ErrDenied
	}
	back, err := filepath.Rel(root, resolved)
	if err != nil {
		return "", ErrDenied
	}
	// Re-run the lexical checks on where the link really points, so a visible
	// symlink cannot expose a hidden file or a non-note file.
	return cleanRel(filepath.ToSlash(back))
}

// missingOrDenied decides the error for a path that does not exist. If the
// nearest existing ancestor resolves outside root, the answer is ErrDenied, so
// "exists outside" and "does not exist outside" look the same.
func missingOrDenied(root, full string) error {
	dir := filepath.Dir(full)
	for len(dir) > len(root) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			if resolved != root && !within(root, resolved) {
				return ErrDenied
			}
			return ErrNotFound
		}
		dir = filepath.Dir(dir)
	}
	return ErrNotFound
}

func (r *fsReader) Read(ctx context.Context, topic, relPath string) (Note, error) {
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}
	root, err := r.root(topic)
	if err != nil {
		return Note{}, err
	}
	rel, err := cleanRel(relPath)
	if err != nil {
		return Note{}, err
	}
	target, err := resolve(root, rel)
	if err != nil {
		return Note{}, err
	}

	// Open the path that was checked, through os.Root so a swap after the
	// check still cannot leave the folder.
	rt, err := os.OpenRoot(root)
	if err != nil {
		return Note{}, ErrNotFound
	}
	defer rt.Close()
	f, err := rt.Open(target)
	if err != nil {
		return Note{}, ErrNotFound
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return Note{}, ErrDenied
	}
	if info.Size() > MaxReadBytes {
		return Note{}, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxReadBytes+1))
	if err != nil {
		return Note{}, ErrNotFound
	}
	if len(data) > MaxReadBytes { // grew after Stat
		return Note{}, ErrTooLarge
	}
	if hiddenCard(data) { // an unapproved session card (task 17)
		return Note{}, ErrNotFound
	}
	n := Note{Path: rel, Body: string(data), UpdatedAt: info.ModTime()}
	n.Superseded, n.SupersededBy, n.ReviewBy = staleMarkers(data)
	return n, nil
}

func (r *fsReader) List(ctx context.Context, topic string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := r.root(topic)
	if err != nil {
		return nil, err
	}
	out := []string{}
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if p == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		relOS, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(relOS)
		if !allowedExt(rel) {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			// Only list links that Read would accept and that point at a file.
			target, err := resolve(root, rel)
			if err != nil {
				return nil
			}
			info, err := os.Stat(filepath.Join(root, filepath.FromSlash(target)))
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
		} else if !d.Type().IsRegular() {
			return nil
		}
		target, err := resolve(root, rel)
		if err != nil || hiddenFile(root, target) {
			return nil
		}
		out = append(out, rel)
		return nil
	})
	if walkErr != nil {
		if ce := ctx.Err(); ce != nil {
			return nil, ce
		}
		return nil, ErrNotFound
	}
	sort.Strings(out)
	return out, nil
}
