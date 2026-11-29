package approval_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"doot/internal/approval"
	"doot/internal/store"
)

type call struct {
	id, event, detail string
	req               store.Request // the request after applying the mutation to a blank one
}

type fakeRecorder struct {
	mu    sync.Mutex
	calls []call
	err   error
}

func (f *fakeRecorder) Apply(_ context.Context, id, event, detail string, mutate func(*store.Request)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	r := store.Request{ID: id, State: store.StateInputRequired}
	if mutate != nil {
		mutate(&r)
	}
	f.calls = append(f.calls, call{id, event, detail, r})
	return nil
}

func (f *fakeRecorder) last() call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func (f *fakeRecorder) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

func recorded(t *testing.T) (*approval.Queue, *fakeRecorder) {
	t.Helper()
	q, _ := newQueue(t)
	rec := &fakeRecorder{}
	q.SetRecorder(rec)
	_ = q.Submit(ctx, item("t1"))
	return q, rec
}

// Every decision is written to the audit trail before it takes effect.
func TestDecisionsAreRecordedInTheAuditTrail(t *testing.T) {
	t.Run("approved as drafted", func(t *testing.T) {
		q, rec := recorded(t)
		if err := q.Approve(ctx, "t1", "DRAFT: because it is simple"); err != nil {
			t.Fatal(err)
		}
		c := rec.last()
		if c.id != "t1" || c.event != store.EventApproved || c.req.State != store.StateCompleted ||
			c.req.Verdict != "approved" || c.req.FinalText != "DRAFT: because it is simple" || c.req.DecidedAt == nil {
			t.Fatalf("recorded %+v", c)
		}
	})
	t.Run("edited", func(t *testing.T) {
		q, rec := recorded(t)
		_ = q.Approve(ctx, "t1", "Owner's version")
		c := rec.last()
		if c.event != store.EventEdited || c.req.Verdict != "edited" || c.req.FinalText != "Owner's version" {
			t.Fatalf("recorded %+v", c)
		}
	})
	t.Run("rejected", func(t *testing.T) {
		q, rec := recorded(t)
		_ = q.Reject(ctx, "t1")
		c := rec.last()
		if c.event != store.EventRejected || c.req.State != store.StateRejected || c.req.Verdict != "rejected" ||
			c.req.FinalText != "" || c.req.DecidedAt == nil {
			t.Fatalf("recorded %+v", c)
		}
	})
}

// If the decision cannot be written down, it does not happen.
func TestDecisionDoesNotHappenIfItCannotBeRecorded(t *testing.T) {
	q, rec := recorded(t)
	rec.err = errors.New("disk full")
	if err := q.Approve(ctx, "t1", "x"); !errors.Is(err, approval.ErrAudit) {
		t.Fatalf("approve err = %v, want ErrAudit", err)
	}
	if err := q.Reject(ctx, "t1"); !errors.Is(err, approval.ErrAudit) {
		t.Fatalf("reject err = %v, want ErrAudit", err)
	}
	if got, _ := q.Get(ctx, "t1"); got.State != approval.StatePending {
		t.Fatalf("state = %v after a failed record", got.State)
	}
	if out, _ := q.Outcome(ctx, "caller-1", "t1"); out.State != approval.StatePending {
		t.Fatal("the asker could see a decision that was never recorded")
	}
	rec.err = nil // recovers
	if err := q.Approve(ctx, "t1", "x"); err != nil {
		t.Fatalf("approve after recovery: %v", err)
	}
}

func TestNothingIsRecordedForRefusedDecisions(t *testing.T) {
	q, rec := recorded(t)
	_ = q.Approve(ctx, "t1", "   ")             // invalid text
	_ = q.Approve(ctx, "missing", "x")          // unknown
	_ = q.Reject(ctx, "missing")                // unknown
	if err := q.Reject(ctx, "t1"); err != nil { // decided once
		t.Fatal(err)
	}
	_ = q.Reject(ctx, "t1")          // again
	_ = q.Approve(ctx, "t1", "late") // after the decision
	if rec.n() != 1 {
		t.Fatalf("recorded %d decisions, want exactly 1", rec.n())
	}
}

func TestConcurrentDecisionsAreRecordedOnce(t *testing.T) {
	q, rec := recorded(t)
	var wg sync.WaitGroup
	var wins atomic.Int32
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
	if wins.Load() != 1 || rec.n() != 1 {
		t.Fatalf("wins=%d recorded=%d, want 1 and 1", wins.Load(), rec.n())
	}
}

func TestPageReportsAFailedRecordAndChangesNothing(t *testing.T) {
	p := newPage(t)
	rec := &fakeRecorder{err: errors.New("disk full")}
	p.q.SetRecorder(rec)
	_ = p.q.Submit(ctx, item("t1"))
	csrf := csrfFor(t, p, "t1")

	for _, c := range []struct {
		path string
		form url.Values
	}{
		{"/request/t1/approve", url.Values{"text": {"x"}, "csrf": {csrf}}},
		{"/request/t1/reject", url.Values{"csrf": {csrf}}},
	} {
		r := p.owner(t, http.MethodPost, c.path, c.form)
		if r.StatusCode != http.StatusInternalServerError {
			t.Errorf("%s = %d, want 500", c.path, r.StatusCode)
		}
		if strings.Contains(r.body, "disk full") {
			t.Errorf("the error detail reached the page: %q", r.body)
		}
	}
	if got, _ := p.q.Get(ctx, "t1"); got.State != approval.StatePending {
		t.Fatal("a decision that could not be recorded took effect")
	}
}
