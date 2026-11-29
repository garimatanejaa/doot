package a2aserver

import (
	"context"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/agent"
)

// Pending is a drafted answer waiting for the owner's decision.
type Pending struct {
	TaskID   a2a.TaskID
	CallerID string
	Topic    string
	Question string
	Draft    agent.Answer
}

// OutcomeState is where a pending request stands.
type OutcomeState int

const (
	OutcomePending OutcomeState = iota
	OutcomeApproved
	OutcomeRejected
)

// Outcome is the owner's decision on a pending request. Text is the final
// answer (possibly edited by the owner) when approved.
type Outcome struct {
	State   OutcomeState
	Text    string
	Sources []agent.Source
}

// Approvals holds drafts for the owner. cmd/doot adapts the owner's approval
// queue (package approval) to this interface; the executor needs only these two methods.
type Approvals interface {
	// Submit queues a draft. It must not block on the owner.
	Submit(ctx context.Context, p Pending) error
	// Outcome returns the decision for a task. A task that does not exist, or
	// belongs to another caller, returns an error.
	Outcome(ctx context.Context, callerID string, taskID a2a.TaskID) (Outcome, error)
}
