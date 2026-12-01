// Package store is the SQLite access layer: callers, requests and the audit log.
package store

import (
	"context"
	"time"
)

// Caller is a colleague (or their agent) allowed to send tasks.
type Caller struct {
	ID        string
	Name      string
	TokenHash string
	PublicKey string // base64 Ed25519 public key for signed requests (task 19), or ""
	CreatedAt time.Time
	RevokedAt *time.Time
	Topics    []string // topics this caller may ask about, sorted
}

// Request states.
const (
	StateSubmitted     = "submitted"
	StateWorking       = "working"
	StateInputRequired = "input-required"
	StateCompleted     = "completed"
	StateRejected      = "rejected"
	StateFailed        = "failed"
)

// Audit events. Every state change on a request writes one of these.
const (
	EventReceived    = "received"     // the request arrived from an authenticated caller
	EventModeDecided = "mode_decided" // the policy gate chose auto, ask or never
	EventDrafted     = "drafted"      // the agent produced a draft
	EventQueued      = "queued"       // the draft is waiting for the owner
	EventApproved    = "approved"     // the owner approved the draft as written
	EventEdited      = "edited"       // the owner edited, then approved
	EventRejected    = "rejected"     // the owner rejected it
	EventFailed      = "failed"       // something went wrong; the asker got a generic failure
	EventDelivered   = "delivered"    // the final reply was handed to the asker
)

// Source is a note a draft was drawn from.
type Source struct {
	Path         string    `json:"path"`
	UpdatedAt    time.Time `json:"updated_at"`
	Superseded   bool      `json:"superseded,omitempty"`
	SupersededBy string    `json:"superseded_by,omitempty"`
	ReviewBy     time.Time `json:"review_by,omitzero"`
}

// Request mirrors an A2A task: the question, how it was handled, and the reply.
type Request struct {
	ID           string
	CallerID     string
	Topic        string
	Question     string
	State        string
	Mode         string
	DraftText    string
	DraftSources []Source
	FinalText    string // the reply delivered to the asker (or approved by the owner)
	Verdict      string // approved, edited or rejected, once the owner decides
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DecidedAt    *time.Time
}

// AuditEntry is one append-only audit row.
type AuditEntry struct {
	ID        int64
	RequestID string
	At        time.Time
	Event     string
	Detail    string // short, structured, never a secret
}

// Exported is a request with its caller's name and its full audit trail.
// It carries no token or token hash.
type Exported struct {
	Request
	CallerName string
	Events     []AuditEntry
}

// ExportFilter narrows an export. The zero value exports everything.
type ExportFilter struct {
	Since     time.Time // only requests created at or after this time
	RequestID string    // only this request
}

// Store is the persistence contract. Audit rows are never updated or deleted,
// and there is deliberately no method that could.
type Store interface {
	CallerByTokenHash(ctx context.Context, hash string) (Caller, error)

	// RecordRequest stores a new request and its "received" audit row together.
	RecordRequest(ctx context.Context, r Request) error
	// Apply changes a request and appends an audit row in one transaction.
	// mutate may be nil for an event that changes nothing. A terminal state
	// cannot be left, and identity fields cannot be rewritten.
	Apply(ctx context.Context, id, event, detail string, mutate func(*Request)) error
	GetRequest(ctx context.Context, id string) (Request, error)
	Audit(ctx context.Context, requestID string) ([]AuditEntry, error)
	Export(ctx context.Context, f ExportFilter) ([]Exported, error)
}
