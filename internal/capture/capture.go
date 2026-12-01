// Package capture reads the owner's local Claude Code transcripts for projects
// on an opt-in allowlist and turns each non-trivial session into one redacted
// summary input (task 15). It runs only on the owner's laptop and writes
// nothing; session cards (task 16) are made from its output.
//
// What it guarantees (hard rule 8):
//   - Only <Root>/<ProjectDir(path)> folders of allowlisted projects are
//     opened. The transcripts root itself is never listed.
//   - Symlinks and subfolders (subagent transcripts) are not followed.
//   - A session is dropped whole if any record's cwd is outside its project,
//     because folder names can collide (/a/b-c and /a/b/c).
//   - Only the owner's prompts, the assistant's visible text, the names of
//     tools used and the project-relative paths of edited files are kept. Tool
//     results, thinking, attachments and API request records are ignored.
//   - Every kept string passes redact.Scrub; if that fails the session is
//     dropped (fail closed).
package capture

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"doot/internal/redact"
)

// Defaults and caps.
const (
	DefaultMinPrompts = 3
	DefaultQuiet      = 30 * time.Minute
	maxFile           = 64 << 20 // a transcript larger than this is skipped
	maxLine           = 8 << 20  // a single record larger than this is ignored
	maxText           = 4000     // characters kept per prompt or reply
	maxItems          = 200      // prompts or replies kept per session
)

// Project is one allowlisted project.
type Project struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"` // absolute, cleaned
	// Summary is "structured" (default: cards built by code, nothing leaves
	// the laptop) or "model" (the owner opts this project in to sending its
	// redacted session text to a model for a better summary).
	Summary string `yaml:"summary,omitempty"`
}

// Options configure Collect.
type Options struct {
	Root       string    // Claude Code's transcripts folder, usually ~/.claude/projects
	Projects   []Project // the allowlist; empty means nothing is read
	MinPrompts int       // a session with fewer prompts and no edited files is trivial (default 3)
	Quiet      time.Duration
	// Since skips sessions that ended before it (zero: no limit).
	Since time.Time
	Now   func() time.Time

	onOpen func(path string) // tests: every path opened
}

// Input is one session, ready to be summarized into a card.
type Input struct {
	Project     string
	SessionID   string
	Title       string
	Branch      string
	Start, End  time.Time
	Prompts     []string // the owner's own prompts, redacted
	Replies     []string // the assistant's visible text, redacted
	FilesEdited []string // project-relative, sorted
	Tools       []string // tool names used, sorted
	Redactions  map[string]int
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ProjectDir is the folder name Claude Code uses for a project path: every
// character other than an ASCII letter or digit becomes '-'.
func ProjectDir(path string) string {
	b := []byte(path)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// LoadAllowlist reads the capture allowlist file:
//
//	projects:
//	  - name: doot
//	    path: /Users/me/work/doot
func LoadAllowlist(file string) ([]Project, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Projects []Project `yaml:"projects"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("capture allowlist: %w", err)
	}
	seenName, seenPath := map[string]bool{}, map[string]bool{}
	for i := range doc.Projects {
		p := &doc.Projects[i]
		if !nameRE.MatchString(p.Name) {
			return nil, fmt.Errorf("capture allowlist: invalid project name %q (lowercase letters, digits, - and _)", p.Name)
		}
		if !filepath.IsAbs(p.Path) {
			return nil, fmt.Errorf("capture allowlist: project %s: path must be absolute", p.Name)
		}
		p.Path = filepath.Clean(p.Path)
		if p.Path == string(filepath.Separator) {
			return nil, fmt.Errorf("capture allowlist: project %s: path cannot be the root folder", p.Name)
		}
		switch p.Summary {
		case "":
			p.Summary = SummaryStructured
		case SummaryStructured, SummaryModel:
		default:
			return nil, fmt.Errorf("capture allowlist: project %s: summary must be structured or model", p.Name)
		}
		if seenName[p.Name] || seenPath[p.Path] {
			return nil, fmt.Errorf("capture allowlist: project %s is listed twice", p.Name)
		}
		seenName[p.Name], seenPath[p.Path] = true, true
	}
	return doc.Projects, nil
}

// Collect returns one Input per non-trivial, finished session of each
// allowlisted project, oldest first. A missing project folder is not an error.
func Collect(o Options) ([]Input, error) {
	if o.MinPrompts <= 0 {
		o.MinPrompts = DefaultMinPrompts
	}
	if o.Quiet <= 0 {
		o.Quiet = DefaultQuiet
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if len(o.Projects) > 0 && !filepath.IsAbs(o.Root) {
		return nil, errors.New("capture: transcripts root must be an absolute path")
	}
	var out []Input
	for _, p := range o.Projects {
		if !filepath.IsAbs(p.Path) || !nameRE.MatchString(p.Name) {
			return nil, fmt.Errorf("capture: invalid allowlist entry %q", p.Name)
		}
		p.Path = filepath.Clean(p.Path)
		dir := filepath.Join(o.Root, ProjectDir(p.Path))
		fi, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() { // a symlink or a file: not followed
			continue
		}
		o.opened(dir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			in, ok := o.readSession(p, filepath.Join(dir, e.Name()), strings.TrimSuffix(e.Name(), ".jsonl"))
			if ok {
				out = append(out, in)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

func (o Options) opened(p string) {
	if o.onOpen != nil {
		o.onOpen(p)
	}
}

// record holds only the fields capture uses; everything else is ignored.
type record struct {
	Type        string          `json:"type"`
	Cwd         string          `json:"cwd"`
	GitBranch   string          `json:"gitBranch"`
	Timestamp   string          `json:"timestamp"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	AITitle     string          `json:"aiTitle"`
	Message     json.RawMessage `json:"message"`
}

type message struct {
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Name  string `json:"name"`
	Input struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	} `json:"input"`
}

var editTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

func (o Options) readSession(p Project, path, id string) (Input, bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return Input{}, false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxFile {
		return Input{}, false
	}
	o.opened(path)

	in := Input{Project: p.Name, SessionID: id}
	files, tools := map[string]bool{}, map[string]bool{}
	sawCwd := false
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := readLine(r)
		if len(line) > 0 {
			var rec record
			if json.Unmarshal(line, &rec) == nil {
				if rec.Cwd != "" {
					if !within(p.Path, filepath.Clean(rec.Cwd)) {
						return Input{}, false // another project's record: drop the session
					}
					sawCwd = true
				}
				o.apply(&in, rec, p, files, tools)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return Input{}, false
		}
	}
	if !sawCwd || in.Start.IsZero() {
		return Input{}, false
	}
	in.FilesEdited = sortedKeys(files)
	in.Tools = sortedKeys(tools)

	// Trivial or unfinished sessions do not make a card.
	if len(in.Replies) == 0 || (len(in.Prompts) < o.MinPrompts && len(in.FilesEdited) == 0) {
		return Input{}, false
	}
	if o.Now().Sub(in.End) < o.Quiet || (!o.Since.IsZero() && in.End.Before(o.Since)) {
		return Input{}, false
	}
	if !scrubInput(&in) {
		return Input{}, false
	}
	return in, true
}

// readLine returns the next line; a line over maxLine is skipped (returned empty).
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	tooLong := false
	for {
		chunk, isPrefix, err := r.ReadLine()
		if !tooLong {
			buf = append(buf, chunk...)
			if len(buf) > maxLine {
				buf, tooLong = nil, true
			}
		}
		if err != nil || !isPrefix {
			return buf, err
		}
	}
}

func (o Options) apply(in *Input, rec record, p Project, files, tools map[string]bool) {
	if rec.Type == "ai-title" && rec.AITitle != "" {
		in.Title = rec.AITitle
		return
	}
	if (rec.Type != "user" && rec.Type != "assistant") || rec.IsSidechain || rec.IsMeta {
		return
	}
	if ts, err := time.Parse(time.RFC3339Nano, rec.Timestamp); err == nil {
		if in.Start.IsZero() || ts.Before(in.Start) {
			in.Start = ts
		}
		if ts.After(in.End) {
			in.End = ts
		}
	}
	if rec.GitBranch != "" {
		in.Branch = rec.GitBranch
	}
	var m message
	if json.Unmarshal(rec.Message, &m) != nil || len(m.Content) == 0 {
		return
	}
	var blocks []block
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		blocks = []block{{Type: "text", Text: s}}
	} else if json.Unmarshal(m.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch {
		case b.Type == "text" && rec.Type == "user":
			if t := strings.TrimSpace(b.Text); t != "" && !isHarnessText(t) && len(in.Prompts) < maxItems {
				in.Prompts = append(in.Prompts, cut(t))
			}
		case b.Type == "text" && rec.Type == "assistant":
			if t := strings.TrimSpace(b.Text); t != "" && len(in.Replies) < maxItems {
				in.Replies = append(in.Replies, cut(t))
			}
		case b.Type == "tool_use" && rec.Type == "assistant" && b.Name != "":
			if len(b.Name) <= 100 {
				tools[b.Name] = true
			}
			if editTools[b.Name] {
				fp := b.Input.FilePath
				if fp == "" {
					fp = b.Input.NotebookPath
				}
				if rel, ok := relInside(p.Path, fp); ok {
					files[rel] = true
				}
			}
		}
		// tool_result, thinking, images and anything else: ignored.
	}
}

// isHarnessText reports text the harness, not the owner, put in a user turn.
func isHarnessText(t string) bool {
	for _, p := range []string{"<command-", "<local-command-", "<system-reminder>", "<bash-", "<task-notification>", "Caveat: "} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func cut(s string) string {
	r := []rune(s)
	if len(r) > maxText {
		return string(r[:maxText]) + "…"
	}
	return s
}

func within(root, p string) bool {
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

func relInside(root, p string) (string, bool) {
	if p == "" || !filepath.IsAbs(p) {
		return "", false
	}
	p = filepath.Clean(p)
	if !within(root, p) || p == root {
		return "", false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// scrubInput redacts every string; false if the redactor fails.
func scrubInput(in *Input) bool {
	var matched []string
	scrub := func(s *string) bool {
		c, rules, err := redact.Scrub(*s)
		if err != nil {
			return false
		}
		*s, matched = c, append(matched, rules...)
		return true
	}
	for _, s := range []*string{&in.Title, &in.Branch} {
		if !scrub(s) {
			return false
		}
	}
	for _, list := range [][]string{in.Prompts, in.Replies, in.FilesEdited, in.Tools} {
		for i := range list {
			if !scrub(&list[i]) {
				return false
			}
		}
	}
	if c := redact.Count(matched); len(c) > 0 {
		in.Redactions = c
	}
	return true
}
