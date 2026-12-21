// Package pane is the Doot pane: a small terminal screen, made for the cmux
// Dock but usable in any terminal. It shows who is asking you, what your agent
// wants to send, and what colleagues have answered, and it raises the alerts.
//
// Your own approvals still happen on the owner page, which it opens beside the
// terminal. It cannot approve an answer itself: the key it holds only lists.
package pane

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"doot/internal/asker"
	"doot/internal/desk"
	"doot/internal/outbox"
)

// Alerts is what the pane needs from cmux. *cmux.Client satisfies it.
type Alerts interface {
	Notify(ctx context.Context, surface, title, body string) error
	TellAgent(ctx context.Context, surface, text string) error
	Status(ctx context.Context, n int) error
	OpenBrowser(ctx context.Context, url string) error
}

// Options configure a Pane.
type Options struct {
	Box *outbox.Box
	// Connect gives a client for a colleague by id.
	Connect func(ctx context.Context, id string) (desk.Client, error)
	// Incoming lists questions waiting for you; nil when your own Doot is not connected.
	Incoming func(ctx context.Context) ([]Incoming, error)
	OwnerURL string
	Alerts   Alerts // nil outside cmux
	// Lead reports whether this pane is the one that checks and alerts. With
	// two panes open, only one does.
	Lead  func() bool
	Now   func() time.Time
	Width func() int
	Color bool
	Every time.Duration // how often to look
}

const (
	sendTimeout  = 2 * time.Minute
	checkTimeout = 30 * time.Second
	stuckAfter   = 3 * time.Minute
	giveUpAfter  = 24 * time.Hour // the server forgets a task after this
	showDone     = 5
)

// Pane is one running pane.
type Pane struct {
	o Options

	numbers map[string]int // item to number; a number is never given to another item
	items   map[int]string
	seen    map[string]bool // incoming requests already alerted
	badge   int

	view   view
	detail string // what is shown instead of the list
	note   string // one line under the list
}

type view struct {
	incoming []Incoming
	inErr    bool
	mine     []outbox.Question
}

// New returns a Pane.
func New(o Options) *Pane {
	if o.Every <= 0 {
		o.Every = 5 * time.Second
	}
	return &Pane{o: o, numbers: map[string]int{}, items: map[int]string{}, seen: map[string]bool{}, badge: -1}
}

// Run shows the pane until ctx ends, in closes or you type q.
func (p *Pane) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()

	// The network is slow at times, so looking happens beside the screen.
	views := make(chan view)
	again := make(chan struct{}, 1)
	go func() {
		for {
			v := p.look(ctx)
			select {
			case views <- v:
			case <-ctx.Done():
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-again:
			case <-time.After(p.o.Every):
			}
		}
	}()

	last := ""
	draw := func(force bool) {
		s := p.Screen()
		if force || s != last {
			fmt.Fprint(out, "\x1b[H\x1b[2J\x1b[3J", s, "> ")
			last = s
		}
	}
	draw(true)
	for {
		select {
		case <-ctx.Done():
			return nil
		case v := <-views:
			p.view = v
			draw(false)
		case line, ok := <-lines:
			if !ok || strings.EqualFold(strings.TrimSpace(line), "q") {
				return nil
			}
			if act := p.Command(ctx, line); act != nil {
				go func() {
					act()
					select {
					case again <- struct{}{}:
					default:
					}
				}()
			}
			draw(true)
		}
	}
}

// Refresh looks once and keeps what it saw. Run does this on its own.
func (p *Pane) Refresh(ctx context.Context) { p.view = p.look(ctx) }

func (p *Pane) look(ctx context.Context) view {
	var v view
	lead := p.o.Lead()
	if p.o.Incoming != nil {
		ictx, cancel := context.WithTimeout(ctx, 10*time.Second)
		in, err := p.o.Incoming(ictx)
		cancel()
		v.incoming, v.inErr = in, err != nil
		if lead && err == nil {
			p.alertIncoming(ctx, in)
		}
	}
	if lead {
		p.checkWaiting(ctx)
	}
	v.mine, _ = p.o.Box.List()
	if lead {
		p.alertMine(ctx, v)
	}
	return v
}

func (p *Pane) alertIncoming(ctx context.Context, in []Incoming) {
	for _, r := range in {
		if p.seen[r.ID] {
			continue
		}
		p.seen[r.ID] = true
		if p.o.Alerts != nil {
			_ = p.o.Alerts.Notify(ctx, "", line(r.Asker, 60)+" asks about "+line(r.Topic, 60), "“"+line(r.Question, 200)+"”")
		}
	}
}

// checkWaiting asks again about questions a colleague has not answered.
func (p *Pane) checkWaiting(ctx context.Context) {
	qs, err := p.o.Box.List()
	if err != nil {
		return
	}
	now := p.o.Now()
	for _, q := range qs {
		switch {
		case q.State == outbox.Sending && now.Sub(q.UpdatedAt) > stuckAfter:
			p.end(q.Ref, outbox.Sending, "Doot stopped while sending this, so it may or may not have arrived.")
		case q.State == outbox.Waiting && now.Sub(q.AskedAt) > giveUpAfter:
			p.end(q.Ref, outbox.Waiting, "No answer within a day. Ask again if you still need it.")
		case q.State == outbox.Waiting && now.Sub(q.CheckedAt) >= pause(now.Sub(q.AskedAt)):
			cctx, cancel := context.WithTimeout(ctx, checkTimeout)
			r, err := p.check(cctx, q)
			cancel()
			_, _ = p.o.Box.Update(q.Ref, func(q *outbox.Question) error {
				if err != nil {
					q.CheckedAt = now.UTC() // their Doot may be asleep; try again later
					return nil
				}
				desk.Apply(q, r, now)
				return nil
			})
		}
	}
}

// pause is how long to leave a question alone, by its age.
func pause(age time.Duration) time.Duration {
	if age < 10*time.Minute {
		return 10 * time.Second
	}
	return time.Minute
}

func (p *Pane) end(ref string, from outbox.State, why string) {
	_, _ = p.o.Box.Update(ref, func(q *outbox.Question) error {
		if q.State == from {
			q.State, q.Note, q.Told = outbox.Failed, why, false
		}
		return nil
	})
}

func (p *Pane) check(ctx context.Context, q outbox.Question) (asker.Result, error) {
	c, err := p.o.Connect(ctx, q.Colleague)
	if err != nil {
		return asker.Result{}, err
	}
	return c.Check(ctx, q.TaskID)
}

var errSettled = errors.New("already handled")

func (p *Pane) alertMine(ctx context.Context, v view) {
	need := len(v.incoming)
	for _, q := range v.mine {
		if q.State == outbox.Held {
			need++
		}
		if q.Told || q.State == outbox.Sending || q.State == outbox.Waiting {
			continue
		}
		// Mark it first: one alert that gets lost is better than one every few seconds.
		if _, err := p.o.Box.Update(q.Ref, func(x *outbox.Question) error {
			if x.Told || x.State != q.State {
				return errSettled
			}
			x.Told = true
			return nil
		}); err != nil || p.o.Alerts == nil {
			continue
		}
		about := line(q.Topic, 60) + ": “" + line(q.Text, 160) + "”"
		switch q.State {
		case outbox.Held:
			_ = p.o.Alerts.Notify(ctx, "", "Send this to "+q.Name+"?", about)
			continue
		case outbox.Dropped:
		case outbox.Answered:
			_ = p.o.Alerts.Notify(ctx, q.Surface, q.Name+" answered", about)
		default:
			_ = p.o.Alerts.Notify(ctx, q.Surface, "No answer from "+q.Name, about)
		}
		if q.Surface != "" && !q.Read {
			// Only our own words: the answer itself reaches the agent through the
			// tool, marked as data.
			_ = p.o.Alerts.TellAgent(ctx, q.Surface, "There is news on your question "+q.Ref+
				". Read it with Doot's check_answer tool, using that ref.")
		}
	}
	if p.o.Alerts != nil && need != p.badge {
		if p.o.Alerts.Status(ctx, need) == nil {
			p.badge = need
		}
	}
}

// Command handles one typed line. It returns work to do beside the screen, or nil.
func (p *Pane) Command(ctx context.Context, text string) func() {
	p.detail, p.note = "", ""
	f := strings.Fields(strings.ToLower(text))
	if len(f) == 0 {
		return nil
	}
	n := 0
	if _, err := fmt.Sscanf(f[0], "%d", &n); err != nil || p.items[n] == "" {
		p.note = "Type one of the numbers above."
		return nil
	}
	kind, id, _ := strings.Cut(p.items[n], ":")
	verb := ""
	if len(f) > 1 {
		verb = f[1]
	}
	if kind == "in" {
		return p.openRequest(ctx, id)
	}
	q, err := p.o.Box.Get(id)
	if err != nil {
		p.note = "That question is gone."
		return nil
	}
	if q.State != outbox.Held {
		p.detail = p.describe(q)
		return nil
	}
	switch verb {
	case "send":
		return p.send(ctx, q)
	case "drop":
		_, _ = p.o.Box.Update(q.Ref, func(q *outbox.Question) error {
			if q.State != outbox.Held {
				return errSettled
			}
			q.State, q.Told = outbox.Dropped, false
			return nil
		})
		p.view.mine, _ = p.o.Box.List()
		p.note = "Not sent."
		return nil
	}
	p.note = fmt.Sprintf("To send it, type: %d send. To keep it here, type: %d drop.", n, n)
	return nil
}

func (p *Pane) openRequest(ctx context.Context, id string) func() {
	link := strings.TrimSuffix(p.o.OwnerURL, "/") + "/request/" + url.PathEscape(id)
	if p.o.Alerts == nil {
		p.note = "Review it at " + link
		return nil
	}
	p.note = "Opening it beside the terminal. If asked, the user name is owner."
	return func() { _ = p.o.Alerts.OpenBrowser(ctx, link) }
}

// send is your yes. Only the program that moves the question out of Held sends it.
func (p *Pane) send(ctx context.Context, q outbox.Question) func() {
	sent, err := p.o.Box.Update(q.Ref, func(x *outbox.Question) error {
		if x.State != outbox.Held {
			return errSettled
		}
		x.State, x.Told = outbox.Sending, true
		return nil
	})
	if err != nil {
		p.note = "That question was already handled."
		return nil
	}
	p.view.mine, _ = p.o.Box.List()
	p.note = "Sending to " + sent.Name + "."
	return func() {
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		var r asker.Result
		c, err := p.o.Connect(sctx, sent.Colleague)
		if err == nil {
			r, err = c.Ask(sctx, sent.Topic, sent.Text)
		}
		_, _ = p.o.Box.Update(sent.Ref, func(x *outbox.Question) error {
			if err != nil {
				x.State, x.Note, x.Told = outbox.Failed, asker.Clean(err.Error(), 300), false
				return nil
			}
			desk.Apply(x, r, p.o.Now())
			return nil
		})
	}
}
