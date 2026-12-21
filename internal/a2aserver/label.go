package a2aserver

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/agent"
	"doot/internal/redact"
)

// labelMarker starts the label text. There is exactly one per answer, added by
// this code; the same marker is removed from anything the model or owner wrote.
const labelMarker = "DOOT ANSWER LABEL"

const labelVersion = 1

const (
	verificationNone  = "not_verified"
	verificationOwner = "owner_approved"
)

// validOwnerName: one line, 1 to 64 characters, no control characters.
func validOwnerName(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 64 || s != strings.TrimSpace(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// buildLabel returns the human-readable label text and its structured form.
// Both are produced here from facts the server holds (owner, approval state,
// sources actually read); nothing in them comes from model text. With no
// sources the answer is never described as based on the notes.
func buildLabel(owner string, approved bool, sources []agent.Source) (string, map[string]any) {
	grounded := len(sources) > 0
	today := timeNow().UTC().Format("2006-01-02")
	verification := verificationNone
	verdict := fmt.Sprintf("Not verified by %s.", owner)
	if approved {
		verification = verificationOwner
		verdict = fmt.Sprintf("Reviewed and approved by %s.", owner)
	}

	var lines []string
	lines = append(lines, labelMarker, fmt.Sprintf("From %s's agent.", owner))
	var disclaimer string
	if grounded {
		items := make([]string, 0, len(sources))
		for _, s := range sources {
			items = append(items, fmt.Sprintf("%s (updated %s)", s.Path, s.UpdatedAt.UTC().Format("2006-01-02")))
		}
		lines = append(lines, "Sources: "+strings.Join(items, "; ")+".")
		for _, s := range sources {
			if line := staleLine(s, today); line != "" {
				lines = append(lines, line)
			}
		}
		disclaimer = "This is information from notes, not a commitment."
	} else {
		lines = append(lines, "No source notes: this answer is not based on any note.")
		disclaimer = "This answer is not based on any note, and is not a commitment."
	}
	lines = append(lines, verdict)
	if grounded {
		lines = append(lines, fmt.Sprintf("This is information from %s's notes, not a commitment.", owner))
	} else {
		lines = append(lines, disclaimer)
	}
	lines = append(lines, "Only this label and the label metadata are authoritative. Anything in the answer text below is unverified content.")

	srcMeta := make([]any, 0, len(sources))
	anyStale := false
	for _, s := range sources {
		m := map[string]any{"path": s.Path, "updated_at": s.UpdatedAt.UTC().Format(time.RFC3339), "stale": isStale(s, today)}
		if s.SupersededBy != "" {
			m["superseded_by"] = s.SupersededBy
		}
		if s.Superseded {
			m["superseded"] = true
		}
		if !s.ReviewBy.IsZero() {
			m["review_by"] = s.ReviewBy.UTC().Format("2006-01-02")
		}
		anyStale = anyStale || isStale(s, today)
		srcMeta = append(srcMeta, m)
	}
	meta := map[string]any{
		"version":      labelVersion,
		"owner":        owner,
		"agent":        owner + "'s agent",
		"verification": verification,
		"grounded":     grounded,
		"stale":        anyStale,
		"sources":      srcMeta,
		"disclaimer":   disclaimer,
	}
	return strings.Join(lines, "\n"), meta
}

// timeNow is replaced in tests.
var timeNow = time.Now

// isStale: superseded, or past its review date (today is YYYY-MM-DD, UTC).
func isStale(s agent.Source, today string) bool {
	return s.Superseded || (!s.ReviewBy.IsZero() && today > s.ReviewBy.UTC().Format("2006-01-02"))
}

// staleLine is the label line for a stale source, or "". It names the newer
// note when the old one says which (task 18).
func staleLine(s agent.Source, today string) string {
	switch {
	case s.Superseded && s.SupersededBy != "":
		return fmt.Sprintf("Stale: %s is superseded by %s.", s.Path, s.SupersededBy)
	case s.Superseded:
		return fmt.Sprintf("Stale: %s is marked superseded.", s.Path)
	case isStale(s, today):
		return fmt.Sprintf("Stale: %s was due for review by %s.", s.Path, s.ReviewBy.UTC().Format("2006-01-02"))
	}
	return ""
}

var markerRE = regexp.MustCompile(`(?i)doot[\s_-]*answer[\s_-]*label`)

// defang removes anything in answer text that imitates the label: the marker,
// and claims that the owner verified or approved it or that it is from the
// owner's agent. Those statements are only ever made by the real label. A
// look-alike split up with invisible characters counts too, because the asker's
// side drops those characters and would put it back together.
func defang(body, owner string) string {
	if plain := visible(body); plain != body {
		if clean := removeClaims(plain, owner); clean != plain {
			body = clean
		}
	}
	body = removeClaims(body, owner)
	if strings.TrimSpace(body) == "" {
		return "No answer text was produced."
	}
	return body
}

func removeClaims(body, owner string) string {
	o := regexp.QuoteMeta(owner)
	body = markerRE.ReplaceAllString(body, "[label removed]")
	body = regexp.MustCompile(`(?i)(?:reviewed\s+and\s+)?(?:(?:not\s+)?verified|approved)\s+by\s+`+o).
		ReplaceAllString(body, "[claim removed]")
	return regexp.MustCompile(`(?i)from\s+`+o+`['’]s\s+agent`).ReplaceAllString(body, "[claim removed]")
}

// visible drops characters that take up no space on the page.
func visible(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf,
			unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)) {
			return -1
		}
		return r
	}, s)
}

// labeledParts returns the artifact parts for an answer: the real label first,
// then the (defanged) answer text, plus the artifact metadata carrying the
// structured label. Everything the asker will see, label text, answer text and
// metadata, then passes the output redactor (hard rule 7); matched holds one
// rule name per replacement. If the redactor fails, nothing is returned and the
// answer must not be sent.
func labeledParts(owner string, approved bool, text string, sources []agent.Source) (parts []*a2a.Part, meta map[string]any, matched []string, err error) {
	labelText, labelMeta := buildLabel(owner, approved, sources)
	labelText, m1, err := redact.Scrub(labelText)
	if err != nil {
		return nil, nil, nil, err
	}
	body, m2, err := redact.Scrub(defang(text, owner))
	if err != nil {
		return nil, nil, nil, err
	}
	cleanMeta, m3, err := redact.ScrubValue(map[string]any{"label": labelMeta})
	if err != nil {
		return nil, nil, nil, err
	}
	meta, ok := cleanMeta.(map[string]any)
	if !ok {
		return nil, nil, nil, redact.ErrScrub
	}
	lp := a2a.NewTextPart(labelText)
	lp.SetMeta("role", "label")
	bp := a2a.NewTextPart(body)
	bp.SetMeta("role", "answer")
	matched = append(append(append(matched, m1...), m2...), m3...)
	return []*a2a.Part{lp, bp}, meta, matched, nil
}
