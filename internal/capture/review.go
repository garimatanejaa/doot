package capture

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"doot/internal/redact"
)

// Owner review (task 17). Draft cards wait in the review folder. Approve
// moves one into the sessions topic folder with status: approved; Reject
// drops it. Both leave a marker (<card>.published or <card>.rejected) so
// `capture cards` does not write the session again. The notes reader serves
// only approved cards (internal/notes), so a draft that lands in the notes
// folder by mistake is still never visible to a caller.

const (
	cardSource      = "claude-code-session"
	publishedSuffix = ".published"
	rejectedSuffix  = ".rejected"
	maxCardBytes    = 1 << 20
	draftFooter     = "Draft: not reviewed by the owner."
)

var cardFileRE = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-([A-Za-z0-9][A-Za-z0-9_-]{0,127})\.md$`)

// Draft is one card waiting for review.
type Draft struct {
	File    string // relative to the review folder, slash-separated
	Project string
	Date    string
	Title   string
	Summary string
}

// ListDrafts returns the draft cards in the review folder, oldest first.
func ListDrafts(review string) ([]Draft, error) {
	projects, err := os.ReadDir(review)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Draft
	for _, pd := range projects {
		if !pd.IsDir() || pd.Type()&fs.ModeSymlink != 0 || !nameRE.MatchString(pd.Name()) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(review, pd.Name()))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if !f.Type().IsRegular() || !cardFileRE.MatchString(f.Name()) {
				continue
			}
			rel := pd.Name() + "/" + f.Name()
			_, fm, _, err := readDraft(review, rel)
			if err != nil {
				continue
			}
			out = append(out, Draft{File: rel, Project: str(fm, "project"), Date: str(fm, "date"),
				Title: oneLine(str(fm, "title"), 80), Summary: str(fm, "summary")})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}

// Approve publishes the draft at rel (relative to review) into
// <notes>/<project>/<file>, which must be the sessions topic folder. The card
// is redacted again (the owner may have edited it), marked approved with the
// time, and never overwrites a published card. It returns the published path.
func Approve(review, rel, notes string, now time.Time) (string, error) {
	path, _, doc, err := readDraft(review, rel)
	if err != nil {
		return "", err
	}
	project, name := filepath.Base(filepath.Dir(path)), filepath.Base(path)
	body := doc.body

	setKey(doc.node, "status", "approved")
	setKey(doc.node, "approved_at", now.UTC().Format(time.RFC3339))
	head, err := yaml.Marshal(doc.node)
	if err != nil {
		return "", err
	}
	body = strings.Replace(body, draftFooter, "Reviewed and approved by the owner on "+now.UTC().Format("2006-01-02")+".", 1)
	text, _, err := redact.Scrub("---\n" + string(head) + "---\n" + body)
	if err != nil {
		return "", errors.New("capture: redaction failed; card not published")
	}

	if notes, err = filepath.Abs(notes); err != nil {
		return "", err
	}
	absReview, err := filepath.Abs(review)
	if err != nil {
		return "", err
	}
	if within(absReview, notes) || within(notes, absReview) {
		return "", errors.New("capture: the review folder and the notes folder must be separate")
	}
	pdir := filepath.Join(notes, project)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(pdir); err != nil || !fi.IsDir() {
		return "", errors.New("capture: the notes project folder is not a plain folder")
	}
	dest := filepath.Join(pdir, name)
	if err := writeNew(dest, []byte(text), 0o644); err != nil {
		return "", err
	}
	if err := mark(path, publishedSuffix); err != nil {
		return dest, err
	}
	return dest, os.Remove(path)
}

// Reject drops the draft at rel and leaves a marker so it is not captured again.
func Reject(review, rel string) error {
	path, _, _, err := readDraft(review, rel)
	if err != nil {
		return err
	}
	if err := mark(path, rejectedSuffix); err != nil {
		return err
	}
	return os.Remove(path)
}

// decided reports whether a card at path was already published or rejected.
func decided(path string) bool {
	for _, s := range []string{publishedSuffix, rejectedSuffix} {
		if _, err := os.Lstat(path + s); err == nil {
			return true
		}
	}
	return false
}

func mark(path, suffix string) error {
	f, err := os.OpenFile(path+suffix, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s\n", time.Now().UTC().Format(time.RFC3339))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

type parsedCard struct {
	node *yaml.Node // the front matter mapping
	body string     // everything after the closing ---
}

// readDraft checks rel names <project>/<date>-<session>.md inside review, is a
// regular file (not a symlink), and is a session card in draft whose front
// matter agrees with its place.
func readDraft(review, rel string) (string, map[string]any, parsedCard, error) {
	var zero parsedCard
	bad := func(msg string) (string, map[string]any, parsedCard, error) {
		return "", nil, zero, errors.New("capture: " + msg)
	}
	if rel == "" || filepath.IsAbs(rel) || strings.Contains(rel, "\\") {
		return bad("give the card's path inside the review folder, like doot/2026-11-30-<session>.md")
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 2 || !nameRE.MatchString(parts[0]) {
		return bad("give the card's path inside the review folder, like doot/2026-11-30-<session>.md")
	}
	m := cardFileRE.FindStringSubmatch(parts[1])
	if m == nil {
		return bad("not a card file name")
	}
	pdir := filepath.Join(review, parts[0])
	if fi, err := os.Lstat(pdir); err != nil || !fi.IsDir() {
		return bad("no such card")
	}
	path := filepath.Join(pdir, parts[1])
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return bad("no such card")
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return bad("no such card")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCardBytes+1))
	if err != nil || len(data) > maxCardBytes {
		return bad("card unreadable or too large")
	}
	pc, fm, err := splitCard(data)
	if err != nil {
		return "", nil, zero, err
	}
	switch {
	case str(fm, "source") != cardSource:
		return bad("not a session card")
	case str(fm, "status") != "draft":
		return bad("card is not a draft")
	case str(fm, "project") != parts[0] || str(fm, "session") != m[2] || str(fm, "date") != m[1]:
		return bad("card's project, session or date does not match its file name")
	}
	return path, fm, pc, nil
}

func splitCard(data []byte) (parsedCard, map[string]any, error) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return parsedCard{}, nil, errors.New("capture: not a session card (no front matter)")
	}
	rest := data[4:]
	end := bytes.Index(rest, []byte("\n---\n"))
	if end < 0 {
		return parsedCard{}, nil, errors.New("capture: front matter is not closed")
	}
	block := rest[:end+1]
	var doc yaml.Node
	if err := yaml.Unmarshal(block, &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return parsedCard{}, nil, errors.New("capture: front matter is not valid YAML")
	}
	var fm map[string]any
	if err := doc.Content[0].Decode(&fm); err != nil {
		return parsedCard{}, nil, errors.New("capture: front matter is not valid YAML")
	}
	return parsedCard{node: doc.Content[0], body: string(rest[end+5:])}, fm, nil
}

func str(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return v
	case time.Time: // an unquoted date
		return v.Format("2006-01-02")
	}
	return ""
}

func setKey(m *yaml.Node, key, value string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle}
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle})
}

// writeNew writes data to path atomically and fails if path exists.
func writeNew(path string, data []byte, mode os.FileMode) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("capture: %s already exists", filepath.Base(path))
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".card-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("capture: %s already exists", filepath.Base(path))
		}
		return err
	}
	return nil
}
