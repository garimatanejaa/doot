package policy_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"doot/internal/config"
	"doot/internal/policy"
	"doot/internal/store"
)

type fakeCallers struct {
	byID map[string]store.Caller
	err  error
}

func (f *fakeCallers) CallerByID(_ context.Context, id string) (store.Caller, error) {
	if f.err != nil {
		return store.Caller{}, f.err
	}
	c, ok := f.byID[id]
	if !ok {
		return store.Caller{}, store.ErrNotFound
	}
	return c, nil
}

var topics = []config.Topic{
	{Name: "status", Description: "Project status", Mode: config.ModeAuto},
	{Name: "decisions", Description: "Why we decided", Mode: config.ModeAsk},
	{Name: "salaries", Description: "Pay", Mode: config.ModeNever},
	{Name: "extra", Description: "Extra", Mode: config.ModeAuto},
}

func newGate() (*policy.CallerGate, *fakeCallers) {
	now := time.Now()
	fc := &fakeCallers{byID: map[string]store.Caller{
		"alice":   {ID: "alice", Topics: []string{"decisions", "ghost", "salaries", "status"}},
		"bob":     {ID: "bob", Topics: []string{"extra"}},
		"revoked": {ID: "revoked", Topics: []string{"status"}, RevokedAt: &now},
		"nobody":  {ID: "nobody"}, // no topics
	}}
	return policy.NewGate(fc, topics), fc
}

func TestDecide(t *testing.T) {
	g, _ := newGate()
	cases := []struct {
		name, caller, topic string
		want                policy.Mode
	}{
		{"auto topic, allowed", "alice", "status", policy.ModeAuto},
		{"ask topic, allowed", "alice", "decisions", policy.ModeAsk},
		{"never topic, allowed", "alice", "salaries", policy.ModeNever},
		{"other caller's topic", "alice", "extra", policy.ModeNever},
		{"in caller_topics but not in topics.yaml", "alice", "ghost", policy.ModeNever},
		{"in neither", "alice", "nothing", policy.ModeNever},
		{"unknown caller", "mallory", "status", policy.ModeNever},
		{"empty caller", "", "status", policy.ModeNever},
		{"revoked caller", "revoked", "status", policy.ModeNever},
		{"caller with no topics", "nobody", "status", policy.ModeNever},
		{"empty topic", "alice", "", policy.ModeNever},
		{"wrong case", "alice", "STATUS", policy.ModeNever},
		{"padded", "alice", " status", policy.ModeNever},
		{"traversal", "alice", "../status", policy.ModeNever},
		{"null byte", "alice", "status\x00", policy.ModeNever},
		{"bob's own topic", "bob", "extra", policy.ModeAuto},
		{"bob asks alice's topic", "bob", "status", policy.ModeNever},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := g.Decide(context.Background(), c.caller, c.topic)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != c.want {
				t.Fatalf("Decide(%q,%q) = %q, want %q", c.caller, c.topic, got, c.want)
			}
		})
	}
}

func TestDecideStoreErrorFailsClosed(t *testing.T) {
	g, fc := newGate()
	fc.err = errors.New("db down")
	got, err := g.Decide(context.Background(), "alice", "status")
	if err == nil {
		t.Fatal("expected the store error to be returned")
	}
	if got != policy.ModeNever {
		t.Fatalf("mode = %q on store error, want never", got)
	}
}

// Revocation is read at decision time, not cached at startup.
func TestDecideSeesRevocationImmediately(t *testing.T) {
	g, fc := newGate()
	if m, _ := g.Decide(context.Background(), "alice", "status"); m != policy.ModeAuto {
		t.Fatalf("before revoke = %q", m)
	}
	now := time.Now()
	c := fc.byID["alice"]
	c.RevokedAt = &now
	fc.byID["alice"] = c
	if m, _ := g.Decide(context.Background(), "alice", "status"); m != policy.ModeNever {
		t.Fatalf("after revoke = %q, want never", m)
	}
}

func TestUnknownConfiguredModeIsNever(t *testing.T) {
	fc := &fakeCallers{byID: map[string]store.Caller{"a": {ID: "a", Topics: []string{"t"}}}}
	g := policy.NewGate(fc, []config.Topic{{Name: "t", Mode: "yolo"}})
	if m, _ := g.Decide(context.Background(), "a", "t"); m != policy.ModeNever {
		t.Fatalf("mode = %q", m)
	}
}

func TestAllowedTopics(t *testing.T) {
	g, _ := newGate()
	got, err := g.AllowedTopics(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	// Allowed for alice AND configured AND not "never"; sorted; with descriptions.
	want := []policy.Skill{
		{Topic: "decisions", Description: "Why we decided"},
		{Topic: "status", Description: "Project status"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	for _, id := range []string{"mallory", "", "revoked", "nobody"} {
		got, err := g.AllowedTopics(context.Background(), id)
		if err != nil || len(got) != 0 {
			t.Fatalf("caller %q: got %+v, %v; want none", id, got, err)
		}
	}
}

func TestAllowedTopicsStoreErrorReturnsNothing(t *testing.T) {
	g, fc := newGate()
	fc.err = errors.New("db down")
	got, err := g.AllowedTopics(context.Background(), "alice")
	if err == nil || len(got) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestModeValues(t *testing.T) {
	if policy.ModeAuto != "auto" || policy.ModeAsk != "ask" || policy.ModeNever != "never" {
		t.Fatal("mode values changed")
	}
}
