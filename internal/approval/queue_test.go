package approval_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"doot/internal/approval"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)} }
func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *clock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func item(id string) approval.Item {
	return approval.Item{
		ID: id, CallerID: "caller-1", Topic: "decisions", Question: "Why Go?",
		DraftText:    "DRAFT: because it is simple",
		DraftSources: []approval.Source{{Path: "a.md", UpdatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)}},
	}
}

func newQueue(t *testing.T) (*approval.Queue, *clock) {
	t.Helper()
	c := newClock()
	return approval.NewQueue(5, time.Hour, c.Now), c
}

var ctx = context.Background()

func TestSubmitAndList(t *testing.T) {
	q, _ := newQueue(t)
	if err := q.Submit(ctx, item("t1")); err != nil {
		t.Fatal(err)
	}
	if err := q.Submit(ctx, item("t2")); err != nil {
		t.Fatal(err)
	}
	pend := q.Pending(ctx)
	if len(pend) != 2 || pend[0].ID != "t1" || pend[1].ID != "t2" { // oldest first
		t.Fatalf("pending = %+v", pend)
	}
	got, err := q.Get(ctx, "t1")
	if err != nil || got.State != approval.StatePending || got.Question != "Why Go?" || got.CreatedAt.IsZero() {
		t.Fatalf("got %+v, %v", got, err)
	}
	// Returned items are copies.
	got.DraftSources[0].Path = "mutated"
	again, _ := q.Get(ctx, "t1")
	if again.DraftSources[0].Path != "a.md" {
		t.Fatal("Get returned a reference into the queue")
	}
}

func TestSubmitValidation(t *testing.T) {
	q, _ := newQueue(t)
	for name, mutate := range map[string]func(*approval.Item){
		"no id":        func(i *approval.Item) { i.ID = "" },
		"no caller":    func(i *approval.Item) { i.CallerID = "" },
		"no topic":     func(i *approval.Item) { i.Topic = "" },
		"no question":  func(i *approval.Item) { i.Question = "  " },
		"bad id chars": func(i *approval.Item) { i.ID = "../x" },
		"decided":      func(i *approval.Item) { i.State = approval.StateApproved },
	} {
		it := item("t1")
		mutate(&it)
		if err := q.Submit(ctx, it); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := q.Submit(ctx, item("dup")); err != nil {
		t.Fatal(err)
	}
	if err := q.Submit(ctx, item("dup")); err == nil {
		t.Fatal("duplicate id accepted")
	}
}

func TestApproveUnedited(t *testing.T) {
	q, _ := newQueue(t)
	_ = q.Submit(ctx, item("t1"))
	if err := q.Approve(ctx, "t1", "DRAFT: because it is simple"); err != nil {
		t.Fatal(err)
	}
	got, _ := q.Get(ctx, "t1")
	if got.State != approval.StateApproved || got.Verdict != approval.VerdictApproved ||
		got.FinalText != "DRAFT: because it is simple" || got.DecidedAt.IsZero() {
		t.Fatalf("got %+v", got)
	}
	if len(q.Pending(ctx)) != 0 {
		t.Fatal("decided item still pending")
	}
}

func TestApproveEdited(t *testing.T) {
	q, _ := newQueue(t)
	_ = q.Submit(ctx, item("t1"))
	if err := q.Approve(ctx, "t1", "  Because the owner says so.  "); err != nil {
		t.Fatal(err)
	}
	got, _ := q.Get(ctx, "t1")
	if got.Verdict != approval.VerdictEdited || got.FinalText != "Because the owner says so." {
		t.Fatalf("got %+v", got)
	}
	if got.DraftText != "DRAFT: because it is simple" {
		t.Fatal("the original draft was overwritten")
	}
}

func TestReject(t *testing.T) {
	q, _ := newQueue(t)
	_ = q.Submit(ctx, item("t1"))
	if err := q.Reject(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	got, _ := q.Get(ctx, "t1")
	if got.State != approval.StateRejected || got.Verdict != approval.VerdictRejected || got.FinalText != "" {
		t.Fatalf("got %+v", got)
	}
}

func TestDecisionsAreFinal(t *testing.T) {
	q, _ := newQueue(t)
	_ = q.Submit(ctx, item("t1"))
	_ = q.Reject(ctx, "t1")
	for name, err := range map[string]error{
		"approve after reject": q.Approve(ctx, "t1", "text"),
		"reject again":         q.Reject(ctx, "t1"),
	} {
		if err != approval.ErrAlreadyDecided {
			t.Errorf("%s: err = %v, want ErrAlreadyDecided", name, err)
		}
	}
	if err := q.Approve(ctx, "nope", "x"); err != approval.ErrNotFound {
		t.Errorf("unknown approve = %v", err)
	}
	if err := q.Reject(ctx, "nope"); err != approval.ErrNotFound {
		t.Errorf("unknown reject = %v", err)
	}
}

func TestApproveTextValidation(t *testing.T) {
	q, _ := newQueue(t)
	_ = q.Submit(ctx, item("t1"))
	for name, text := range map[string]string{
		"empty": "", "blank": " \n\t ", "too long": strings.Repeat("x", approval.MaxFinalTextRunes+1),
	} {
		if err := q.Approve(ctx, "t1", text); err == nil || err == approval.ErrNotFound || err == approval.ErrAlreadyDecided {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
	if got, _ := q.Get(ctx, "t1"); got.State != approval.StatePending {
		t.Fatal("a rejected edit changed the state")
	}
	if err := q.Approve(ctx, "t1", strings.Repeat("é", approval.MaxFinalTextRunes)); err != nil {
		t.Fatalf("text at the limit refused: %v", err)
	}
}

// Two owners clicking at once: exactly one decision wins.
func TestConcurrentDecisionsOnlyOneWins(t *testing.T) {
	q, _ := newQueue(t)
	_ = q.Submit(ctx, item("t1"))
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				err = q.Approve(ctx, "t1", "final")
			} else {
				err = q.Reject(ctx, "t1")
			}
			if err == nil {
				wins.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d decisions succeeded, want 1", wins.Load())
	}
}

func TestBoundedAndExpiring(t *testing.T) {
	q, clk := newQueue(t)
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		if err := q.Submit(ctx, item(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.Submit(ctx, item("f")); err != approval.ErrFull {
		t.Fatalf("6th submit = %v, want ErrFull", err)
	}
	clk.Advance(61 * time.Minute)
	if len(q.Pending(ctx)) != 0 {
		t.Fatal("expired items are still pending")
	}
	if err := q.Submit(ctx, item("f")); err != nil {
		t.Fatalf("submit after expiry: %v", err)
	}
	if _, err := q.Get(ctx, "a"); err != approval.ErrNotFound {
		t.Fatalf("expired item readable: %v", err)
	}
}

// Decided requests must not keep new ones out for the rest of the day.
func TestDecidedItemsMakeRoom(t *testing.T) {
	q, clk := newQueue(t)
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		if err := q.Submit(ctx, item(id)); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Minute)
	}
	_ = q.Approve(ctx, "a", "ok") // approved, but the asker has not collected it yet
	if err := q.Submit(ctx, item("f")); err != approval.ErrFull {
		t.Fatalf("submit = %v, want ErrFull: an answer nobody has seen must be kept", err)
	}
	if got, err := q.Outcome(ctx, "caller-1", "a"); err != nil || got.FinalText != "ok" {
		t.Fatalf("uncollected answer lost: %+v, %v", got, err)
	}
	if err := q.Submit(ctx, item("f")); err != nil { // now a is spent
		t.Fatalf("submit after the answer was collected: %v", err)
	}
	_ = q.Reject(ctx, "b")
	if err := q.Submit(ctx, item("g")); err != nil {
		t.Fatalf("submit after a rejection: %v", err)
	}
	if n := len(q.Pending(ctx)); n != 5 {
		t.Fatalf("pending = %d, want c, d, e, f and g", n)
	}
}

func TestOneCallerCannotFillTheQueue(t *testing.T) {
	q, clk := newQueue(t)
	q.SetMaxPerCaller(2)
	from := func(caller, id string) error {
		it := item(id)
		it.CallerID = caller
		return q.Submit(ctx, it)
	}
	if err := from("mallory", "m1"); err != nil {
		t.Fatal(err)
	}
	if err := from("mallory", "m2"); err != nil {
		t.Fatal(err)
	}
	if err := from("mallory", "m3"); err != approval.ErrFull {
		t.Fatalf("third from one caller = %v, want ErrFull", err)
	}
	if err := from("bob", "b1"); err != nil {
		t.Fatalf("another caller was kept out: %v", err)
	}
	// Leaving an approved answer uncollected does not free a place.
	_ = q.Approve(ctx, "m1", "ok")
	if err := from("mallory", "m3"); err != approval.ErrFull {
		t.Fatalf("uncollected answer freed a place: %v", err)
	}
	clk.Advance(time.Minute)
	if _, err := q.Outcome(ctx, "mallory", "m1"); err != nil {
		t.Fatal(err)
	}
	if err := from("mallory", "m3"); err != nil {
		t.Fatalf("after collecting: %v", err)
	}
}

func TestOutcomeBelongsToTheAsker(t *testing.T) {
	q, clk := newQueue(t)
	_ = q.Submit(ctx, item("t1"))
	got, err := q.Outcome(ctx, "caller-1", "t1")
	if err != nil || got.State != approval.StatePending {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := q.Outcome(ctx, "caller-2", "t1"); err != approval.ErrNotFound {
		t.Fatalf("another caller's outcome = %v", err)
	}
	if _, err := q.Outcome(ctx, "caller-1", "nope"); err != approval.ErrNotFound {
		t.Fatalf("unknown outcome = %v", err)
	}
	// Collecting keeps the item alive, like the task it belongs to.
	for i := 0; i < 3; i++ {
		clk.Advance(40 * time.Minute)
		if _, err := q.Outcome(ctx, "caller-1", "t1"); err != nil {
			t.Fatalf("follow-up %d: %v", i, err)
		}
	}
	_ = q.Approve(ctx, "t1", "ok")
	if got, _ := q.Outcome(ctx, "caller-1", "t1"); got.State != approval.StateApproved || got.FinalText != "ok" {
		t.Fatalf("got %+v", got)
	}
}

func TestRecentDecided(t *testing.T) {
	q, clk := newQueue(t)
	for _, id := range []string{"a", "b", "c"} {
		_ = q.Submit(ctx, item(id))
		clk.Advance(time.Minute)
	}
	_ = q.Reject(ctx, "a")
	clk.Advance(time.Minute)
	_ = q.Approve(ctx, "b", "x")
	rec := q.Recent(ctx, 10)
	if len(rec) != 2 || rec[0].ID != "b" || rec[1].ID != "a" { // newest decision first
		t.Fatalf("recent = %+v", rec)
	}
	if got := q.Recent(ctx, 1); len(got) != 1 {
		t.Fatalf("limit ignored: %d", len(got))
	}
}
