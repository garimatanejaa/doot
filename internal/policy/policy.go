// Package policy decides how a request for a topic is handled.
package policy

import "context"

// Mode is how a topic is answered.
type Mode string

const (
	ModeAuto  Mode = "auto"  // answer immediately
	ModeAsk   Mode = "ask"   // draft, then wait for the owner
	ModeNever Mode = "never" // reject
)

// Gate maps a caller and topic to a Mode.
// An unknown topic or caller must return ModeNever.
type Gate interface {
	Decide(ctx context.Context, callerID, topic string) (Mode, error)
}
