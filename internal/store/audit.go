package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// tsFormat is fixed width, so stored times sort correctly as text.
const tsFormat = "2006-01-02T15:04:05.000000000Z07:00"

// maxDetailBytes bounds one audit detail.
const maxDetailBytes = 8 << 10

var _ Store = (*SQLite)(nil)

var validEvents = map[string]bool{
	EventReceived: true, EventModeDecided: true, EventDrafted: true, EventQueued: true, EventApproved: true,
	EventEdited: true, EventRejected: true, EventFailed: true, EventDelivered: true,
}

var validStates = map[string]bool{
	StateSubmitted: true, StateWorking: true, StateInputRequired: true,
	StateCompleted: true, StateRejected: true, StateFailed: true,
}

func terminal(state string) bool {
	return state == StateCompleted || state == StateRejected || state == StateFailed
}

func ts(t time.Time) string { return t.UTC().Format(tsFormat) }

// RecordRequest stores a new request and its "received" audit row in one transaction.
func (s *SQLite) RecordRequest(ctx context.Context, r Request) error {
	if r.ID == "" || r.CallerID == "" {
		return errors.New("store: a request needs an id and a caller")
	}
	if r.State == "" {
		r.State = StateSubmitted
	}
	if !validStates[r.State] {
		return fmt.Errorf("store: unknown state %q", r.State)
	}
	now := time.Now().UTC()
	src, err := json.Marshal(nonNil(r.DraftSources))
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: record request: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx, `INSERT INTO requests
		(id, caller_id, topic, question, state, mode, draft_text, draft_sources, final_text, verdict, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.CallerID, r.Topic, r.Question, r.State, r.Mode, r.DraftText, string(src), r.FinalText, r.Verdict, ts(now), ts(now)); err != nil {
		return fmt.Errorf("store: record request: %w", err)
	}
	if err := appendAudit(ctx, tx, r.ID, EventReceived, "", now); err != nil {
		return err
	}
	return tx.Commit()
}

func nonNil(s []Source) []Source {
	if s == nil {
		return []Source{}
	}
	return s
}

func appendAudit(ctx context.Context, tx *sql.Tx, id, event, detail string, at time.Time) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit (request_id, at, event, detail) VALUES (?, ?, ?, ?)`,
		id, ts(at), event, detail); err != nil {
		return fmt.Errorf("store: write audit row: %w", err)
	}
	return nil
}

// Apply changes a request and appends an audit row, all or nothing.
func (s *SQLite) Apply(ctx context.Context, id, event, detail string, mutate func(*Request)) error {
	if !validEvents[event] {
		return fmt.Errorf("store: unknown audit event %q", event)
	}
	if len(detail) > maxDetailBytes {
		return errors.New("store: audit detail is too large")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: apply: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	orig, err := scanRequest(tx.QueryRowContext(ctx, requestCols+` WHERE id = ?`, id))
	if err != nil {
		return err
	}
	r := orig
	r.DraftSources = append([]Source(nil), orig.DraftSources...)
	if mutate != nil {
		mutate(&r)
	}
	// Identity cannot be rewritten.
	r.ID, r.CallerID, r.Question, r.CreatedAt = orig.ID, orig.CallerID, orig.Question, orig.CreatedAt
	if r.State != orig.State && (terminal(orig.State) || !validStates[r.State]) {
		return fmt.Errorf("%w: %s to %s", ErrInvalidTransition, orig.State, r.State)
	}
	now := time.Now().UTC()
	src, err := json.Marshal(nonNil(r.DraftSources))
	if err != nil {
		return err
	}
	var decided any
	if r.DecidedAt != nil {
		decided = ts(*r.DecidedAt)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE requests SET topic=?, state=?, mode=?, draft_text=?, draft_sources=?,
		final_text=?, verdict=?, updated_at=?, decided_at=? WHERE id=?`,
		r.Topic, r.State, r.Mode, r.DraftText, string(src), r.FinalText, r.Verdict, ts(now), decided, id); err != nil {
		return fmt.Errorf("store: update request: %w", err)
	}
	if err := appendAudit(ctx, tx, id, event, detail, now); err != nil {
		return err
	}
	return tx.Commit()
}

const requestCols = `SELECT id, caller_id, topic, question, state, mode, draft_text, draft_sources, final_text,
	verdict, created_at, updated_at, decided_at FROM requests`

type scanner interface{ Scan(dest ...any) error }

func scanRequest(row scanner) (Request, error) {
	var r Request
	var src, created, updated string
	var decided sql.NullString
	err := row.Scan(&r.ID, &r.CallerID, &r.Topic, &r.Question, &r.State, &r.Mode, &r.DraftText, &src,
		&r.FinalText, &r.Verdict, &created, &updated, &decided)
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	if err != nil {
		return Request{}, fmt.Errorf("store: read request: %w", err)
	}
	if err := json.Unmarshal([]byte(src), &r.DraftSources); err != nil {
		return Request{}, fmt.Errorf("store: bad draft sources: %w", err)
	}
	if r.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return Request{}, fmt.Errorf("store: bad created_at: %w", err)
	}
	if r.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return Request{}, fmt.Errorf("store: bad updated_at: %w", err)
	}
	if decided.Valid {
		t, err := time.Parse(time.RFC3339Nano, decided.String)
		if err != nil {
			return Request{}, fmt.Errorf("store: bad decided_at: %w", err)
		}
		r.DecidedAt = &t
	}
	return r, nil
}

// GetRequest returns one request.
func (s *SQLite) GetRequest(ctx context.Context, id string) (Request, error) {
	return scanRequest(s.db.QueryRowContext(ctx, requestCols+` WHERE id = ?`, id))
}

// Audit returns a request's trail, oldest first.
func (s *SQLite) Audit(ctx context.Context, requestID string) ([]AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, request_id, at, event, detail FROM audit WHERE request_id = ? ORDER BY id`, requestID)
	if err != nil {
		return nil, fmt.Errorf("store: read audit: %w", err)
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var at string
		if err := rows.Scan(&e.ID, &e.RequestID, &at, &e.Event, &e.Detail); err != nil {
			return nil, fmt.Errorf("store: scan audit: %w", err)
		}
		if e.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, fmt.Errorf("store: bad audit time: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Export returns requests, oldest first, each with its caller's name and full audit trail.
func (s *SQLite) Export(ctx context.Context, f ExportFilter) ([]Exported, error) {
	q := requestCols
	var where []string
	var args []any
	if !f.Since.IsZero() {
		where = append(where, "created_at >= ?")
		args = append(args, ts(f.Since))
	}
	if f.RequestID != "" {
		where = append(where, "id = ?")
		args = append(args, f.RequestID)
	}
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := s.db.QueryContext(ctx, q+" ORDER BY created_at, rowid", args...)
	if err != nil {
		return nil, fmt.Errorf("store: export: %w", err)
	}
	var reqs []Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		reqs = append(reqs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	out := make([]Exported, 0, len(reqs))
	for _, r := range reqs {
		ex := Exported{Request: r}
		var name sql.NullString
		if err := s.db.QueryRowContext(ctx, `SELECT name FROM callers WHERE id = ?`, r.CallerID).Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: export caller: %w", err)
		}
		ex.CallerName = name.String
		if ex.Events, err = s.Audit(ctx, r.ID); err != nil {
			return nil, err
		}
		out = append(out, ex)
	}
	return out, nil
}
