package main

import (
	"context"
	"errors"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/a2aserver"
	"doot/internal/agent"
	"doot/internal/approval"
)

// approvalsAdapter lets the A2A executor use the owner's approval queue. The two
// packages do not import each other (see the layout table); this is the seam.
type approvalsAdapter struct{ q *approval.Queue }

var _ a2aserver.Approvals = approvalsAdapter{}

func (a approvalsAdapter) Submit(ctx context.Context, p a2aserver.Pending) error {
	sources := make([]approval.Source, 0, len(p.Draft.Sources))
	for _, s := range p.Draft.Sources {
		sources = append(sources, approval.Source{Path: s.Path, UpdatedAt: s.UpdatedAt,
			Superseded: s.Superseded, SupersededBy: s.SupersededBy, ReviewBy: s.ReviewBy})
	}
	return a.q.Submit(ctx, approval.Item{
		ID: string(p.TaskID), CallerID: p.CallerID, Topic: p.Topic, Question: p.Question,
		DraftText: p.Draft.Text, DraftSources: sources,
	})
}

func (a approvalsAdapter) Outcome(ctx context.Context, callerID string, taskID a2a.TaskID) (a2aserver.Outcome, error) {
	it, err := a.q.Outcome(ctx, callerID, string(taskID))
	if err != nil {
		return a2aserver.Outcome{}, err
	}
	out := a2aserver.Outcome{Text: it.FinalText}
	switch it.State {
	case approval.StateApproved:
		out.State = a2aserver.OutcomeApproved
	case approval.StateRejected:
		out.State = a2aserver.OutcomeRejected
	case approval.StatePending:
		out.State = a2aserver.OutcomePending
	default:
		return a2aserver.Outcome{}, errors.New("approval: unknown state")
	}
	for _, s := range it.DraftSources {
		out.Sources = append(out.Sources, agent.Source{Path: s.Path, UpdatedAt: s.UpdatedAt,
			Superseded: s.Superseded, SupersededBy: s.SupersededBy, ReviewBy: s.ReviewBy})
	}
	return out, nil
}
