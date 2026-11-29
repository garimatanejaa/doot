package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"doot/internal/config"
	"doot/internal/store"
)

type eventJSON struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Event  string    `json:"event"`
	Detail string    `json:"detail"`
}

type requestJSON struct {
	ID           string         `json:"id"`
	CallerID     string         `json:"caller_id"`
	CallerName   string         `json:"caller_name"`
	Topic        string         `json:"topic"`
	Mode         string         `json:"mode"`
	State        string         `json:"state"`
	Verdict      string         `json:"verdict"`
	Question     string         `json:"question"`
	DraftText    string         `json:"draft_text"`
	DraftSources []store.Source `json:"draft_sources"`
	FinalText    string         `json:"final_text"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	DecidedAt    *time.Time     `json:"decided_at"`
	Events       []eventJSON    `json:"events"`
}

func toJSON(ex store.Exported) requestJSON {
	r := requestJSON{
		ID: ex.ID, CallerID: ex.CallerID, CallerName: ex.CallerName, Topic: ex.Topic, Mode: ex.Mode,
		State: ex.State, Verdict: ex.Verdict, Question: ex.Question, DraftText: ex.DraftText,
		DraftSources: ex.DraftSources, FinalText: ex.FinalText, CreatedAt: ex.CreatedAt, UpdatedAt: ex.UpdatedAt,
		DecidedAt: ex.DecidedAt, Events: make([]eventJSON, 0, len(ex.Events)),
	}
	if r.DraftSources == nil {
		r.DraftSources = []store.Source{}
	}
	for _, e := range ex.Events {
		r.Events = append(r.Events, eventJSON{ID: e.ID, At: e.At, Event: e.Event, Detail: e.Detail})
	}
	return r
}

// parseSince accepts a date (UTC midnight) or an RFC 3339 time.
func parseSince(v string) (time.Time, error) {
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--since must be a date (2026-01-31) or an RFC 3339 time")
}

// auditExport writes the audit trail to stdout as JSON lines (one request per
// line, with its events) or CSV (one row per event). It only reads. The export
// holds the questions and replies but never a token or a token hash.
func auditExport(ctx context.Context, args []string, env config.Env, stdout, stderr io.Writer) error {
	fs := newFlags("audit export", stderr)
	format := fs.String("format", "json", "json (one request per line) or csv (one row per event)")
	since := fs.String("since", "", "only requests created on or after this date or time")
	reqID := fs.String("request", "", "only this request id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *format != "json" && *format != "csv" {
		return errors.New("--format must be json or csv")
	}
	var filter store.ExportFilter
	filter.RequestID = *reqID
	if *since != "" {
		t, err := parseSince(*since)
		if err != nil {
			return err
		}
		filter.Since = t
	}

	s, err := store.Open(ctx, env.DBPath)
	if err != nil {
		return err
	}
	defer s.Close()
	rows, err := s.Export(ctx, filter)
	if err != nil {
		return err
	}

	// Write nothing to stdout until the data is in hand, so a failure leaves no partial export.
	var buf strings.Builder
	switch *format {
	case "json":
		enc := json.NewEncoder(&buf)
		for _, ex := range rows {
			if err := enc.Encode(toJSON(ex)); err != nil {
				return err
			}
		}
	case "csv":
		w := csv.NewWriter(&buf)
		_ = w.Write([]string{"request_id", "caller_id", "caller_name", "topic", "mode", "state", "verdict",
			"question", "draft_text", "final_text", "event_id", "event_at", "event", "event_detail"})
		for _, ex := range rows {
			for _, e := range ex.Events {
				_ = w.Write(safeCells(ex.ID, ex.CallerID, ex.CallerName, ex.Topic, ex.Mode, ex.State, ex.Verdict,
					ex.Question, ex.DraftText, ex.FinalText, fmt.Sprint(e.ID), e.At.UTC().Format(time.RFC3339Nano), e.Event, e.Detail))
			}
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return err
		}
	}
	fmt.Fprintln(stderr, "This export contains questions and answers. Keep it private.")
	if *format == "csv" {
		fmt.Fprintln(stderr, "Cells that start with = + - or @ are prefixed with ' so a spreadsheet will not run them.")
	}
	_, err = io.WriteString(stdout, buf.String())
	return err
}

// safeCells defuses spreadsheet formulas: a cell that starts with = + - @ tab or
// carriage return gets a leading apostrophe.
func safeCells(cells ...string) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		if c != "" && strings.ContainsRune("=+-@\t\r", rune(c[0])) {
			c = "'" + c
		}
		out[i] = c
	}
	return out
}
