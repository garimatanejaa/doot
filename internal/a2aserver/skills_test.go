package a2aserver_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	"doot/internal/a2aserver"
	"doot/internal/agent"
	"doot/internal/config"
	"doot/internal/policy"
	"doot/internal/store"
)

type skillRig struct {
	exRig
	callers *fakeCallers
}

// newSkillRig uses the real policy.Gate over the fake caller store.
func newSkillRig(t *testing.T) *skillRig {
	t.Helper()
	callers := newFakeCallers()
	set := func(token string, topics ...string) {
		h := store.HashToken(token)
		c := callers.byHash[h]
		c.Topics = topics
		callers.byHash[h] = c
	}
	callers.add("caller-2", "Other", otherToken)
	set(knownToken, "status", "decisions", "salaries", "ghost")
	set(otherToken, "extra")

	gate := policy.NewGate(callers, []config.Topic{
		{Name: "status", Description: "Project status", Mode: config.ModeAuto},
		{Name: "decisions", Description: "Why we decided", Mode: config.ModeAsk},
		{Name: "salaries", Description: "Pay", Mode: config.ModeNever},
		{Name: "extra", Description: "Extra things", Mode: config.ModeAuto},
	})
	ag := &fakeAgent{ans: agent.Answer{Text: "ok", Sources: []agent.Source{{Path: "a.md", UpdatedAt: time.Now()}}}}
	srv, err := startWith(func(u string) a2aserver.Options {
		o := testOptions(u, callers)
		o.Gate, o.Skills, o.Answerer, o.Approvals = gate, gate, ag, newMemApprovals(5)
		return o
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	r := &skillRig{callers: callers}
	r.srv, r.ag = srv, ag
	return r
}

func skillIDs(card *a2a.AgentCard) []string {
	ids := []string{}
	for _, s := range card.Skills {
		ids = append(ids, s.ID)
	}
	return ids
}

func TestExtendedCardShowsOnlyThisCallersTopics(t *testing.T) {
	r := newSkillRig(t)

	card, err := r.client(t, knownToken).GetExtendedAgentCard(context.Background(), &a2a.GetExtendedAgentCardRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// Allowed for the caller AND configured AND not "never".
	if got := skillIDs(card); !reflect.DeepEqual(got, []string{"decisions", "status"}) {
		t.Fatalf("caller 1 skills = %v", got)
	}
	for _, s := range card.Skills {
		if s.Description == "" || s.Name == "" {
			t.Fatalf("skill without name/description: %+v", s)
		}
	}

	card2, err := r.client(t, otherToken).GetExtendedAgentCard(context.Background(), &a2a.GetExtendedAgentCardRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := skillIDs(card2); !reflect.DeepEqual(got, []string{"extra"}) {
		t.Fatalf("caller 2 skills = %v", got)
	}
}

func TestPublicCardAdvertisesExtendedCardButNoSkills(t *testing.T) {
	r := newSkillRig(t)
	card, err := agentcard.DefaultResolver.Resolve(context.Background(), r.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Skills) != 0 {
		t.Fatalf("public card skills = %+v", card.Skills)
	}
	if !card.Capabilities.ExtendedAgentCard {
		t.Fatal("public card does not advertise the extended card")
	}
}

func TestExtendedCardRefusedToUnknownAndRevokedCallers(t *testing.T) {
	r := newSkillRig(t)
	for name, token := range map[string]string{"unknown": "not-a-token", "no token": ""} {
		cl, err := a2aclient.NewFromCard(context.Background(), mustCard(t, r), a2aclient.WithJSONRPCTransport(authedClient(r.srv, token)))
		if err != nil {
			t.Fatal(err)
		}
		if card, err := cl.GetExtendedAgentCard(context.Background(), &a2a.GetExtendedAgentCardRequest{}); err == nil {
			t.Fatalf("%s: got skills %v", name, skillIDs(card))
		}
	}
	r.callers.revoke(knownToken)
	if card, err := r.client(t, knownToken).GetExtendedAgentCard(context.Background(), &a2a.GetExtendedAgentCardRequest{}); err == nil {
		t.Fatalf("revoked caller got skills %v", skillIDs(card))
	}
}

func mustCard(t *testing.T, r *skillRig) *a2a.AgentCard {
	t.Helper()
	card, err := agentcard.DefaultResolver.Resolve(context.Background(), r.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return card
}

func TestExtendedCardLookupFailureShowsNothing(t *testing.T) {
	r := newSkillRig(t)
	r.callers.mu.Lock()
	r.callers.err = errors.New("db down")
	r.callers.mu.Unlock()
	if card, err := r.client(t, knownToken).GetExtendedAgentCard(context.Background(), &a2a.GetExtendedAgentCardRequest{}); err == nil {
		t.Fatalf("got skills %v while the store was failing", skillIDs(card))
	}
}

// The real gate end to end: refused requests never reach the agent.
func TestRealGateNeverCallsTheModelWhenRefusing(t *testing.T) {
	r := newSkillRig(t)
	cl := r.client(t, knownToken)
	for _, topic := range []string{"extra", "ghost", "salaries", "STATUS", "nothing"} {
		task := r.ask(t, cl, topic, "q")
		if task.Status.State != a2a.TaskStateRejected {
			t.Fatalf("topic %q: state = %s", topic, task.Status.State)
		}
	}
	if r.ag.count() != 0 {
		t.Fatalf("model called %d times for refused topics", r.ag.count())
	}
	if task := r.ask(t, cl, "status", "q"); task.Status.State != a2a.TaskStateCompleted || r.ag.count() != 1 {
		t.Fatalf("allowed topic: state=%s calls=%d", task.Status.State, r.ag.count())
	}
	// A revoked caller is refused even before the gate: the model is still not called.
	r.callers.revoke(knownToken)
	before := r.ag.count()
	if _, err := r.tryAsk(cl, "status", "q"); err == nil {
		t.Fatal("revoked caller was served")
	}
	if r.ag.count() != before {
		t.Fatal("model called for a revoked caller")
	}
}
