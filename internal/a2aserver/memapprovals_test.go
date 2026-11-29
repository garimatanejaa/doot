package a2aserver_test

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/a2aserver"
)

var errApprovalNotFound = errors.New("approvals: not found")

// memApprovals is a small in-memory Approvals for the executor tests.
type memApprovals struct {
	mu    sync.Mutex
	max   int
	ttl   time.Duration
	now   func() time.Time
	items map[a2a.TaskID]*approvalEntry
}

type approvalEntry struct {
	p     a2aserver.Pending
	state a2aserver.OutcomeState
	text  string
	at    time.Time
}

// newMemApprovals returns a stub holding at most max requests, each for
// a2aserver.DefaultTaskTTL.
func newMemApprovals(max int) *memApprovals {
	return newMemApprovalsWith(max, a2aserver.DefaultTaskTTL, time.Now)
}

// newMemApprovalsWith is newMemApprovals with an explicit lifetime and clock.
// Entries expire with their task, so abandoned drafts cannot fill the queue.
func newMemApprovalsWith(max int, ttl time.Duration, now func() time.Time) *memApprovals {
	return &memApprovals{max: max, ttl: ttl, now: now, items: map[a2a.TaskID]*approvalEntry{}}
}

func (m *memApprovals) sweepLocked() {
	now := m.now()
	for id, e := range m.items {
		if now.Sub(e.at) > m.ttl {
			delete(m.items, id)
		}
	}
}

// Submit implements Approvals.
func (m *memApprovals) Submit(_ context.Context, p a2aserver.Pending) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	if _, dup := m.items[p.TaskID]; dup {
		return errors.New("approvals: task already queued")
	}
	if len(m.items) >= m.max {
		return errors.New("approvals: queue is full")
	}
	m.items[p.TaskID] = &approvalEntry{p: p, at: m.now()}
	return nil
}

// Outcome implements Approvals.
func (m *memApprovals) Outcome(_ context.Context, callerID string, taskID a2a.TaskID) (a2aserver.Outcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	e, ok := m.items[taskID]
	if !ok || e.p.CallerID != callerID {
		return a2aserver.Outcome{}, errApprovalNotFound
	}
	e.at = m.now() // activity keeps it alive, like the task it belongs to
	return a2aserver.Outcome{State: e.state, Text: e.text, Sources: e.p.Draft.Sources}, nil
}

// Resolve records the owner's decision. A decided task cannot be decided again.
func (m *memApprovals) Resolve(taskID a2a.TaskID, approved bool, finalText string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	e, ok := m.items[taskID]
	if !ok {
		return errApprovalNotFound
	}
	if e.state != a2aserver.OutcomePending {
		return errors.New("approvals: already decided")
	}
	if approved {
		e.state, e.text = a2aserver.OutcomeApproved, finalText
	} else {
		e.state = a2aserver.OutcomeRejected
	}
	return nil
}

// Pending lists requests still waiting for the owner, oldest id first.
func (m *memApprovals) Pending() []a2aserver.Pending {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	var out []a2aserver.Pending
	for _, e := range m.items {
		if e.state == a2aserver.OutcomePending {
			out = append(out, e.p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}
