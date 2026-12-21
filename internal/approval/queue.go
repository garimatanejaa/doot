// Package approval holds the owner's approval queue and the owner's page.
//
// A draft is parked here when a topic's mode is "ask". Nothing waits on the
// owner: the asker's task stays input-required and the asker collects the
// result later. The queue is in memory for now (the A2A task store is too);
// persistence and the audit trail arrive with task 11.
package approval

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"doot/internal/store"
)

// Verdict is the owner's decision on a drafted answer.
type Verdict string

const (
	VerdictApproved Verdict = "approved" // sent as drafted
	VerdictEdited   Verdict = "edited"   // sent with the owner's changes
	VerdictRejected Verdict = "rejected"
)

// State is where an item stands.
type State int

const (
	StatePending State = iota
	StateApproved
	StateRejected
)

func (s State) String() string {
	switch s {
	case StateApproved:
		return "approved"
	case StateRejected:
		return "rejected"
	}
	return "pending"
}

// MaxFinalTextRunes bounds the text the owner can send back.
const MaxFinalTextRunes = 8000

// Source is a note a draft was drawn from.
type Source struct {
	Path         string
	UpdatedAt    time.Time
	Superseded   bool
	SupersededBy string
	ReviewBy     time.Time
}

// Item is one drafted answer and the owner's decision about it. ID is the
// asker's task id.
type Item struct {
	ID       string
	CallerID string
	Topic    string
	Question string

	DraftText    string
	DraftSources []Source

	State     State
	Verdict   Verdict // set once decided
	FinalText string  // set when approved or edited

	CreatedAt time.Time
	UpdatedAt time.Time
	DecidedAt time.Time

	collected bool // the asker has seen the decision
}

// spent reports whether nobody needs the item any more: the asker has the
// answer, or it was rejected (a rejection reads the same as no item at all).
func (it *Item) spent() bool {
	return it.State == StateRejected || (it.State == StateApproved && it.collected)
}

var (
	ErrNotFound       = errors.New("approval: not found")
	ErrAlreadyDecided = errors.New("approval: already decided")
	ErrFull           = errors.New("approval: queue is full")
	ErrInvalid        = errors.New("approval: invalid")
	// ErrAudit means the decision could not be written to the audit trail, so it did not happen.
	ErrAudit = errors.New("approval: could not record the decision")
)

// Recorder writes owner decisions to the audit trail. *store.SQLite satisfies it.
type Recorder interface {
	Apply(ctx context.Context, id, event, detail string, mutate func(*store.Request)) error
}

// SetRecorder sets where decisions are written. Call it before serving. With a
// recorder set, a decision is written first and only then takes effect.
func (q *Queue) SetRecorder(r Recorder) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.recorder = r
}

var idRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Queue is the owner's in-memory approval queue. It is bounded, and items
// expire after ttl without activity.
type Queue struct {
	mu        sync.Mutex
	max       int
	perCaller int // 0: no limit of its own
	ttl       time.Duration
	now       func() time.Time
	items     map[string]*Item

	notifier Notifier
	recorder Recorder
}

// NewQueue returns a queue holding at most max items, each kept for ttl after
// its last activity.
func NewQueue(max int, ttl time.Duration, now func() time.Time) *Queue {
	if now == nil {
		now = time.Now
	}
	return &Queue{max: max, ttl: ttl, now: now, items: map[string]*Item{}}
}

// SetMaxPerCaller limits how many open items one caller can have, so one caller
// cannot use up the queue for everyone else. Call it before serving.
func (q *Queue) SetMaxPerCaller(n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.perCaller = n
}

// hasRoomLocked reports whether callerID may add an item. When the queue is
// full it drops the item decided longest ago that nobody needs any more; the
// audit trail still has it. Items that wait for the owner or the asker stay.
func (q *Queue) hasRoomLocked(callerID string) bool {
	open := 0
	var oldest *Item
	for _, it := range q.items {
		switch {
		case !it.spent():
			if it.CallerID == callerID {
				open++
			}
		case oldest == nil || it.DecidedAt.Before(oldest.DecidedAt):
			oldest = it
		}
	}
	if q.perCaller > 0 && open >= q.perCaller {
		return false
	}
	if len(q.items) < q.max {
		return true
	}
	if oldest == nil {
		return false
	}
	delete(q.items, oldest.ID)
	return true
}

func (q *Queue) sweepLocked() {
	now := q.now()
	for id, it := range q.items {
		if now.Sub(it.UpdatedAt) > q.ttl {
			delete(q.items, id)
		}
	}
}

func cp(it *Item) Item {
	out := *it
	out.DraftSources = append([]Source(nil), it.DraftSources...)
	return out
}

// Submit parks a draft for the owner. It never blocks.
func (q *Queue) Submit(_ context.Context, it Item) error {
	if !idRE.MatchString(it.ID) || it.CallerID == "" || it.Topic == "" ||
		strings.TrimSpace(it.Question) == "" || it.State != StatePending {
		return ErrInvalid
	}
	q.mu.Lock()
	q.sweepLocked()
	if _, dup := q.items[it.ID]; dup {
		q.mu.Unlock()
		return ErrInvalid
	}
	if !q.hasRoomLocked(it.CallerID) {
		q.mu.Unlock()
		return ErrFull
	}
	now := q.now()
	c := cp(&it)
	c.CreatedAt, c.UpdatedAt = now, now
	q.items[it.ID] = &c
	n, announced := q.notifier, cp(&c)
	q.mu.Unlock()

	// Only a stored item is announced, and never while holding the lock.
	if n != nil {
		n.Notify(announced)
	}
	return nil
}

// Get returns a copy of an item.
func (q *Queue) Get(_ context.Context, id string) (Item, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked()
	it, ok := q.items[id]
	if !ok {
		return Item{}, ErrNotFound
	}
	return cp(it), nil
}

// Pending lists undecided items, oldest first.
func (q *Queue) Pending(_ context.Context) []Item {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked()
	var out []Item
	for _, it := range q.items {
		if it.State == StatePending {
			out = append(out, cp(it))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Recent lists up to n decided items, newest decision first.
func (q *Queue) Recent(_ context.Context, n int) []Item {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked()
	var out []Item
	for _, it := range q.items {
		if it.State != StatePending {
			out = append(out, cp(it))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DecidedAt.After(out[j].DecidedAt) })
	if n >= 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// Approve sends finalText to the asker. If it differs from the draft the
// verdict is "edited". A decision is final.
func (q *Queue) Approve(_ context.Context, id, finalText string) error {
	finalText = strings.TrimSpace(finalText)
	if finalText == "" || utf8.RuneCountInString(finalText) > MaxFinalTextRunes {
		return ErrInvalid
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked()
	it, ok := q.items[id]
	if !ok {
		return ErrNotFound
	}
	if it.State != StatePending {
		return ErrAlreadyDecided
	}
	verdict, event := VerdictApproved, store.EventApproved
	if finalText != strings.TrimSpace(it.DraftText) {
		verdict, event = VerdictEdited, store.EventEdited
	}
	at := q.now()
	if err := q.recordLocked(id, event, verdict, func(r *store.Request) {
		r.State, r.Verdict, r.FinalText, r.DecidedAt = store.StateCompleted, string(verdict), finalText, &at
	}); err != nil {
		return err
	}
	it.State, it.Verdict, it.FinalText = StateApproved, verdict, finalText
	it.DecidedAt, it.UpdatedAt = at, at
	return nil
}

// recordLocked writes a decision to the audit trail before it takes effect.
// The caller holds q.mu, so two decisions cannot interleave.
func (q *Queue) recordLocked(id, event string, verdict Verdict, mutate func(*store.Request)) error {
	if q.recorder == nil {
		return nil
	}
	detail := `{"verdict":"` + string(verdict) + `"}`
	if err := q.recorder.Apply(context.Background(), id, event, detail, mutate); err != nil {
		slog.Error("could not record the owner's decision", "request", id, "err", err)
		return ErrAudit
	}
	return nil
}

// Reject declines to answer. A decision is final.
func (q *Queue) Reject(_ context.Context, id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked()
	it, ok := q.items[id]
	if !ok {
		return ErrNotFound
	}
	if it.State != StatePending {
		return ErrAlreadyDecided
	}
	at := q.now()
	if err := q.recordLocked(id, store.EventRejected, VerdictRejected, func(r *store.Request) {
		r.State, r.Verdict, r.DecidedAt = store.StateRejected, string(VerdictRejected), &at
	}); err != nil {
		return err
	}
	it.State, it.Verdict = StateRejected, VerdictRejected
	it.DecidedAt, it.UpdatedAt = at, at
	return nil
}

// Outcome is what the asker sees: only their own items, and collecting keeps
// the item alive (like the task it belongs to).
func (q *Queue) Outcome(_ context.Context, callerID, id string) (Item, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweepLocked()
	it, ok := q.items[id]
	if !ok || it.CallerID != callerID {
		return Item{}, ErrNotFound
	}
	it.UpdatedAt = q.now()
	it.collected = it.State != StatePending
	return cp(it), nil
}
