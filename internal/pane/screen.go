package pane

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"doot/internal/asker"
	"doot/internal/desk"
	"doot/internal/outbox"
)

// Everything shown here may have been written by a colleague or an agent, so it
// all goes through line or asker.Clean, which drop what could move the cursor.

// line makes text one line of at most max characters.
func line(s string, max int) string {
	return asker.Clean(strings.Join(strings.Fields(asker.Clean(s, 4*max)), " "), max)
}

func (p *Pane) paint(code, s string) string {
	if !p.o.Color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p *Pane) bold(s string) string { return p.paint("1", s) }
func (p *Pane) call(s string) string { return p.paint("1;33", s) } // needs you
func (p *Pane) dim(s string) string  { return p.paint("2", s) }

// number gives an item its number. Numbers are never reused, so "2 send" can
// not hit another question because the list moved while you typed.
func (p *Pane) number(key string) int {
	if n, ok := p.numbers[key]; ok {
		return n
	}
	n := len(p.numbers) + 1
	p.numbers[key], p.items[n] = n, key
	return n
}

// Screen is what the pane shows now.
func (p *Pane) Screen() string {
	if p.detail != "" {
		return p.detail + "\n" + p.dim("Press Enter to go back.") + "\n"
	}
	width := max(24, min(p.o.Width(), 100))
	var b strings.Builder
	item := func(key, head, body string, full bool) {
		n := fmt.Sprintf("%3d  ", p.number(key))
		if !full {
			body = line(body, 2*(width-5))
		}
		fmt.Fprintf(&b, "%s%s\n", p.bold(n), head)
		for _, l := range wrap(body, width-5) {
			fmt.Fprintf(&b, "     %s\n", l)
		}
	}
	section := func(title string) { fmt.Fprintf(&b, "\n%s\n", title) }

	b.WriteString(p.bold("Doot") + "\n")
	var held, open, done []outbox.Question
	for _, q := range p.view.mine {
		switch {
		case q.State == outbox.Held:
			held = append(held, q)
		case q.State.Done():
			done = append([]outbox.Question{q}, done...)
		default:
			open = append(open, q)
		}
	}
	if len(done) > showDone {
		done = done[:showDone]
	}

	if p.view.inErr {
		b.WriteString("\n" + p.dim("Your own Doot is not answering.") + "\n")
	}
	if len(p.view.incoming) > 0 {
		section(p.call("Waiting for your approval"))
		for _, r := range p.view.incoming {
			item("in:"+r.ID, line(r.Asker, 60)+", "+line(r.Topic, 60)+p.ago(r.AskedAt), r.Question, false)
		}
	}
	if len(held) > 0 {
		section(p.call("Your agent wants to send"))
		for _, q := range held { // in full: you are saying yes to every word
			item("q:"+q.Ref, "To "+q.Name+", "+q.Topic, asker.Clean(q.Text, asker.MaxQuestion), true)
			n := p.number("q:" + q.Ref)
			fmt.Fprintf(&b, "     %s\n", p.dim(fmt.Sprintf("%d send, or %d drop", n, n)))
		}
	}
	if len(open) > 0 {
		section(p.bold("With colleagues"))
		for _, q := range open {
			item("q:"+q.Ref, q.Name+", "+q.Topic+p.ago(q.AskedAt), q.Text, false)
		}
	}
	if len(done) > 0 {
		section(p.bold("Answers"))
		for _, q := range done {
			item("q:"+q.Ref, q.Name+", "+outcome(q)+p.ago(q.UpdatedAt), q.Text, false)
		}
	}
	if len(p.view.incoming)+len(p.view.mine) == 0 {
		b.WriteString("\nNothing waiting.\n\n" + strings.Join(wrap("Ask your agent something a colleague would know. Doot shows it here.", width), "\n") + "\n")
	} else {
		b.WriteString("\n" + p.dim("Type a number to open it.") + "\n")
	}
	if p.note != "" {
		b.WriteString(strings.Join(wrap(p.note, width), "\n") + "\n")
	}
	return b.String()
}

func outcome(q outbox.Question) string {
	switch q.State {
	case outbox.Answered:
		if r, err := desk.Result(q); err == nil && r.Verification == "owner_approved" {
			return "answered and approved"
		}
		return "answered"
	case outbox.Declined:
		return "declined"
	case outbox.Dropped:
		return "not sent"
	}
	return "no answer"
}

// describe is the full view of one of your questions.
func (p *Pane) describe(q outbox.Question) string {
	width := max(24, min(p.o.Width(), 100))
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", p.bold(q.Name+", "+q.Topic))
	b.WriteString(strings.Join(wrap(asker.Clean(q.Text, asker.MaxQuestion), width), "\n") + "\n\n")
	switch r, err := desk.Result(q); {
	case err == nil:
		r.TaskID = "" // means nothing to a person
		b.WriteString(strings.Join(wrap(strings.TrimSpace(r.Text()), width), "\n") + "\n")
	case q.State == outbox.Dropped:
		b.WriteString("You chose not to send this.\n")
	case q.State.Done():
		b.WriteString(strings.Join(wrap("No answer. "+asker.Clean(q.Note, 300), width), "\n") + "\n")
	default:
		b.WriteString("No answer yet.\n")
	}
	return b.String()
}

// ago is empty for the first minute, then rough: the screen redraws only when
// the text changes.
func (p *Pane) ago(t time.Time) string {
	d := p.o.Now().Sub(t)
	switch {
	case t.IsZero() || d < time.Minute:
		return ""
	case d < time.Hour:
		return p.dim(fmt.Sprintf(", %d min ago", int(d.Minutes())))
	case d < 48*time.Hour:
		return p.dim(fmt.Sprintf(", %d h ago", int(d.Hours())))
	}
	return p.dim(fmt.Sprintf(", %d days ago", int(d.Hours()/24)))
}

// wrap breaks text at spaces, keeping its own line breaks.
func wrap(s string, width int) []string {
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\t", "  "), "\n") {
		cur, n := "", 0
		for _, w := range strings.Fields(para) {
			for utf8.RuneCountInString(w) > width {
				if cur != "" {
					out, cur, n = append(out, cur), "", 0
				}
				r := []rune(w)
				out, w = append(out, string(r[:width])), string(r[width:])
			}
			l := utf8.RuneCountInString(w)
			switch {
			case cur == "":
				cur, n = w, l
			case n+1+l <= width:
				cur, n = cur+" "+w, n+1+l
			default:
				out, cur, n = append(out, cur), w, l
			}
		}
		out = append(out, cur)
	}
	return out
}
