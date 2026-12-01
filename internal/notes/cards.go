package notes

import (
	"bytes"
	"io"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Session cards (tasks 16 and 17) carry YAML front matter with
// source: claude-code-session. Only cards the owner approved
// (status: approved) are served. A draft, rejected or unreadable card is
// treated as missing, by List and by Read, even when it sits in a topic
// folder by mistake. Notes without that source are not affected.
const sessionSource = "claude-code-session"

// cardHeadBytes is how much of a file List reads to find the front matter.
const cardHeadBytes = 16 << 10

// frontMatter parses YAML front matter at the start of data. ok is false when
// there is none; malformed is true when it starts like front matter but cannot
// be read (block holds the raw text then).
func frontMatter(data []byte) (fm map[string]any, block []byte, ok, malformed bool) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return nil, nil, false, false
	}
	rest := data[4:]
	end := bytes.Index(rest, []byte("\n---"))
	if end < 0 {
		return nil, rest, true, true
	}
	block = rest[:end+1]
	if err := yaml.Unmarshal(block, &fm); err != nil {
		return nil, block, true, true
	}
	return fm, block, true, false
}

// hiddenCard reports whether data starts like a session card that is not approved.
func hiddenCard(data []byte) bool {
	fm, block, ok, malformed := frontMatter(data)
	if !ok {
		return false
	}
	if malformed {
		return bytes.Contains(block, []byte(sessionSource)) // fail closed
	}
	if src, _ := fm["source"].(string); src != sessionSource {
		return false
	}
	status, _ := fm["status"].(string)
	return status != "approved"
}

// staleMarkers reads superseded, superseded_by and review_by from a note.
// superseded_by is kept only if it is a valid note path inside the topic.
func staleMarkers(data []byte) (superseded bool, by string, reviewBy time.Time) {
	fm, _, ok, malformed := frontMatter(data)
	if !ok || malformed {
		return false, "", time.Time{}
	}
	if v, _ := fm["superseded"].(bool); v {
		superseded = true
	}
	if v, ok := fm["superseded_by"].(string); ok && strings.TrimSpace(v) != "" {
		superseded = true
		if rel, err := cleanRel(strings.TrimSpace(v)); err == nil {
			by = rel
		}
	}
	switch v := fm["review_by"].(type) {
	case time.Time:
		reviewBy = v.UTC()
	case string:
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(v)); err == nil {
			reviewBy = t
		}
	}
	return superseded, by, reviewBy
}

// hiddenFile opens target (relative to root, already checked by resolve)
// through os.Root and reports whether it is an unapproved card. Errors count
// as hidden.
func hiddenFile(root, target string) bool {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return true
	}
	defer rt.Close()
	f, err := rt.Open(target)
	if err != nil {
		return true
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, cardHeadBytes))
	if err != nil {
		return true
	}
	return hiddenCard(head)
}
