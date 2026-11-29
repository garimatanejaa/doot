package a2aserver_test

import (
	"context"
	"errors"
	"sync"

	"doot/internal/store"
)

type auditEv struct{ ID, Event, Detail string }

// memAudit is an in-memory AuditLog that can be told to fail on chosen events.
type memAudit struct {
	mu     sync.Mutex
	reqs   map[string]*store.Request
	events []auditEv
	failOn map[string]bool // "record" or an event name
}

func newMemAudit() *memAudit {
	return &memAudit{reqs: map[string]*store.Request{}, failOn: map[string]bool{}}
}

func (m *memAudit) fail(events ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range events {
		m.failOn[e] = true
	}
}

func (m *memAudit) RecordRequest(_ context.Context, r store.Request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failOn["record"] {
		return errors.New("audit unavailable")
	}
	if _, dup := m.reqs[r.ID]; dup {
		return errors.New("duplicate")
	}
	if r.State == "" {
		r.State = store.StateSubmitted
	}
	m.reqs[r.ID] = &r
	m.events = append(m.events, auditEv{r.ID, store.EventReceived, ""})
	return nil
}

func (m *memAudit) Apply(_ context.Context, id, event, detail string, mutate func(*store.Request)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failOn[event] {
		return errors.New("audit unavailable")
	}
	r, ok := m.reqs[id]
	if !ok {
		return store.ErrNotFound
	}
	if mutate != nil {
		mutate(r)
	}
	m.events = append(m.events, auditEv{id, event, detail})
	return nil
}

func (m *memAudit) eventsFor(id string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.events {
		if e.ID == id {
			out = append(out, e.Event)
		}
	}
	return out
}

func (m *memAudit) detailsFor(id string) []auditEv {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []auditEv
	for _, e := range m.events {
		if e.ID == id {
			out = append(out, e)
		}
	}
	return out
}

func (m *memAudit) request(id string) (store.Request, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.reqs[id]
	if !ok {
		return store.Request{}, false
	}
	return *r, true
}

func (m *memAudit) count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.reqs) }
