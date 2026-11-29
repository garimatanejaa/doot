package policy

import (
	"context"
	"errors"
	"sort"

	"doot/internal/config"
	"doot/internal/store"
)

// Callers looks callers up by id. *store.SQLite satisfies it.
type Callers interface {
	CallerByID(ctx context.Context, id string) (store.Caller, error)
}

// Skill is a topic a caller may ask about, as shown on their agent card.
type Skill struct {
	Topic       string
	Description string
}

// CallerGate is the Gate backed by topics.yaml and the caller store. It
// denies by default: only a known, unrevoked caller asking about a topic that
// is both configured and in that caller's caller_topics gets the topic's mode.
type CallerGate struct {
	callers Callers
	topics  map[string]config.Topic
}

var _ Gate = (*CallerGate)(nil)

// NewGate returns a CallerGate over the configured topics.
func NewGate(callers Callers, topics []config.Topic) *CallerGate {
	m := make(map[string]config.Topic, len(topics))
	for _, t := range topics {
		m[t.Name] = t
	}
	return &CallerGate{callers: callers, topics: m}
}

// Decide implements Gate. The caller is read from the store on every call, so
// a revocation takes effect immediately. Any doubt returns ModeNever; a store
// failure returns ModeNever together with the error.
func (g *CallerGate) Decide(ctx context.Context, callerID, topic string) (Mode, error) {
	c, err := g.callers.CallerByID(ctx, callerID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ModeNever, nil
	case err != nil:
		return ModeNever, err
	case c.RevokedAt != nil:
		return ModeNever, nil
	}
	t, ok := g.topics[topic]
	if !ok || !contains(c.Topics, topic) {
		return ModeNever, nil
	}
	switch m := Mode(t.Mode); m {
	case ModeAuto, ModeAsk:
		return m, nil
	}
	return ModeNever, nil
}

// AllowedTopics lists the topics this caller could actually get answers for:
// allowed for them, configured, and not "never". Sorted by name. An unknown or
// revoked caller gets none.
func (g *CallerGate) AllowedTopics(ctx context.Context, callerID string) ([]Skill, error) {
	c, err := g.callers.CallerByID(ctx, callerID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	case c.RevokedAt != nil:
		return nil, nil
	}
	var out []Skill
	for _, name := range c.Topics {
		t, ok := g.topics[name]
		if !ok || (Mode(t.Mode) != ModeAuto && Mode(t.Mode) != ModeAsk) {
			continue
		}
		out = append(out, Skill{Topic: t.Name, Description: t.Description})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Topic < out[j].Topic })
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
