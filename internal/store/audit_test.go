package store_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"doot/internal/store"
)

func seedCaller(t *testing.T, s *store.SQLite) store.Caller {
	t.Helper()
	c, err := s.AddCaller(context.Background(), "Bob Colleague", []string{"status"}, store.HashToken("tok-"+t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newRequest(c store.Caller, id string) store.Request {
	return store.Request{ID: id, CallerID: c.ID, Topic: "status", Question: "How is the project?"}
}

func events(t *testing.T, s *store.SQLite, id string) []string {
	t.Helper()
	list, err := s.Audit(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Event)
	}
	return out
}

func TestRecordRequestWritesTheRequestAndAReceivedRow(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	if err := s.RecordRequest(ctx, newRequest(c, "t1")); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRequest(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateSubmitted || got.Question != "How is the project?" || got.CallerID != c.ID ||
		got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() || got.DecidedAt != nil {
		t.Fatalf("got %+v", got)
	}
	if ev := events(t, s, "t1"); !reflect.DeepEqual(ev, []string{store.EventReceived}) {
		t.Fatalf("events = %v", ev)
	}
}

func TestRecordRequestValidation(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	for name, mutate := range map[string]func(*store.Request){
		"no id":          func(r *store.Request) { r.ID = "" },
		"no caller":      func(r *store.Request) { r.CallerID = "" },
		"unknown caller": func(r *store.Request) { r.CallerID = "c_nobody" },
		"bad state":      func(r *store.Request) { r.State = "bogus" },
	} {
		r := newRequest(c, "t-"+strings.ReplaceAll(name, " ", "-"))
		mutate(&r)
		if err := s.RecordRequest(ctx, r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := s.RecordRequest(ctx, newRequest(c, "dup")); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRequest(ctx, newRequest(c, "dup")); err == nil {
		t.Fatal("duplicate id accepted")
	}
	if ev := events(t, s, "dup"); len(ev) != 1 {
		t.Fatalf("a refused duplicate left audit rows: %v", ev)
	}
}

// Every state change on a request writes its audit row, in order.
func TestApplyUpdatesTheRequestAndAppendsAnAuditRow(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	_ = s.RecordRequest(ctx, newRequest(c, "t1"))

	steps := []struct {
		event, detail string
		mutate        func(*store.Request)
	}{
		{store.EventModeDecided, `{"mode":"ask"}`, func(r *store.Request) { r.Mode = "ask"; r.State = store.StateWorking }},
		{store.EventDrafted, `{"sources":1}`, func(r *store.Request) {
			r.DraftText = "DRAFT"
			r.DraftSources = []store.Source{{Path: "a.md", UpdatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)}}
		}},
		{store.EventQueued, "", func(r *store.Request) { r.State = store.StateInputRequired }},
		{store.EventEdited, `{"verdict":"edited"}`, func(r *store.Request) {
			now := time.Now()
			r.State, r.Verdict, r.FinalText, r.DecidedAt = store.StateCompleted, "edited", "FINAL", &now
		}},
		{store.EventDelivered, `{"state":"completed"}`, nil}, // an audit-only event
	}
	var want []string
	want = append(want, store.EventReceived)
	for _, st := range steps {
		if err := s.Apply(ctx, "t1", st.event, st.detail, st.mutate); err != nil {
			t.Fatalf("%s: %v", st.event, err)
		}
		want = append(want, st.event)
		if got := events(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("after %s: events = %v", st.event, got)
		}
	}
	got, _ := s.GetRequest(ctx, "t1")
	if got.State != store.StateCompleted || got.Mode != "ask" || got.DraftText != "DRAFT" || got.FinalText != "FINAL" ||
		got.Verdict != "edited" || got.DecidedAt == nil || len(got.DraftSources) != 1 || got.DraftSources[0].Path != "a.md" {
		t.Fatalf("got %+v", got)
	}
	if !got.UpdatedAt.After(got.CreatedAt) && !got.UpdatedAt.Equal(got.CreatedAt) {
		t.Fatal("UpdatedAt went backwards")
	}
	list, _ := s.Audit(ctx, "t1")
	for i := 1; i < len(list); i++ {
		if list[i].ID <= list[i-1].ID || list[i].At.Before(list[i-1].At) {
			t.Fatalf("audit order is wrong at %d: %+v", i, list)
		}
	}
	if list[4].Detail != `{"verdict":"edited"}` || list[4].RequestID != "t1" {
		t.Fatalf("audit row = %+v", list[4])
	}
}

// A refused change leaves neither a half-updated request nor an audit row.
func TestApplyIsAtomicAndValidates(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	_ = s.RecordRequest(ctx, newRequest(c, "t1"))
	_ = s.Apply(ctx, "t1", store.EventRejected, "", func(r *store.Request) { r.State = store.StateRejected })
	before, _ := s.GetRequest(ctx, "t1")
	evBefore := events(t, s, "t1")

	cases := map[string]struct {
		id, event string
		mutate    func(*store.Request)
		want      error
	}{
		"unknown event":      {"t1", "exploded", nil, nil},
		"unknown request":    {"nope", store.EventDelivered, nil, store.ErrNotFound},
		"leaving a terminal": {"t1", store.EventApproved, func(r *store.Request) { r.State = store.StateCompleted }, store.ErrInvalidTransition},
		"bad state":          {"t1", store.EventQueued, func(r *store.Request) { r.State = "bogus" }, store.ErrInvalidTransition},
		"huge detail":        {"t1", store.EventDelivered, nil, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			detail := ""
			if name == "huge detail" {
				detail = strings.Repeat("x", 100000)
			}
			err := s.Apply(ctx, c.id, c.event, detail, c.mutate)
			if err == nil {
				t.Fatal("accepted")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
	after, _ := s.GetRequest(ctx, "t1")
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused change modified the request:\n%+v\n%+v", before, after)
	}
	if ev := events(t, s, "t1"); !reflect.DeepEqual(ev, evBefore) {
		t.Fatalf("a refused change wrote audit rows: %v", ev)
	}
}

// The identity of a request cannot be rewritten through the mutate callback.
func TestApplyCannotRewriteIdentityFields(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	_ = s.RecordRequest(ctx, newRequest(c, "t1"))
	orig, _ := s.GetRequest(ctx, "t1")
	_ = s.Apply(ctx, "t1", store.EventDrafted, "", func(r *store.Request) {
		r.ID, r.CallerID, r.Question, r.CreatedAt = "other", "c_other", "changed question", time.Unix(0, 0)
	})
	got, err := s.GetRequest(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != orig.ID || got.CallerID != orig.CallerID || got.Question != orig.Question || !got.CreatedAt.Equal(orig.CreatedAt) {
		t.Fatalf("identity changed: %+v", got)
	}
}

// Rule: nothing updates or deletes audit rows. Enforced by the database itself,
// so it holds even for code that bypasses the store API.
func TestAuditRowsCannotBeChanged(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	_ = s.RecordRequest(ctx, newRequest(c, "t1"))
	_ = s.Apply(ctx, "t1", store.EventDelivered, "ok", nil)

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, stmt := range []string{
		`UPDATE audit SET event = 'forged'`,
		`UPDATE audit SET detail = 'edited' WHERE id = 1`,
		`UPDATE audit SET request_id = 'other'`,
		`DELETE FROM audit WHERE id = 1`,
		`DELETE FROM audit`,
	} {
		if _, err := raw.Exec(stmt); err == nil {
			t.Errorf("%q succeeded", stmt)
		}
	}
	list, _ := s.Audit(ctx, "t1")
	if len(list) != 2 || list[0].Event != store.EventReceived || list[1].Detail != "ok" {
		t.Fatalf("audit rows changed: %+v", list)
	}
	// The API exposes no way to do it either.
	for _, m := range []string{"UpdateAudit", "DeleteAudit", "DeleteRequest", "AppendAudit"} {
		if _, ok := reflect.TypeOf(s).MethodByName(m); ok {
			t.Errorf("store has a %s method", m)
		}
	}
}

func TestAuditSurvivesReopen(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	_ = s.RecordRequest(ctx, newRequest(c, "t1"))
	_ = s.Close()
	s2, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if ev := events(t, s2, "t1"); !reflect.DeepEqual(ev, []string{store.EventReceived}) {
		t.Fatalf("events after reopen = %v", ev)
	}
}

func TestExport(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	c := seedCaller(t, s)
	_ = s.RecordRequest(ctx, newRequest(c, "t1"))
	_ = s.Apply(ctx, "t1", store.EventModeDecided, `{"mode":"auto"}`, func(r *store.Request) { r.Mode = "auto" })
	time.Sleep(5 * time.Millisecond)
	cut := time.Now()
	time.Sleep(5 * time.Millisecond)
	_ = s.RecordRequest(ctx, newRequest(c, "t2"))

	all, err := s.Export(ctx, store.ExportFilter{})
	if err != nil || len(all) != 2 || all[0].ID != "t1" || all[1].ID != "t2" {
		t.Fatalf("all = %+v, %v", all, err)
	}
	if all[0].CallerName != "Bob Colleague" || len(all[0].Events) != 2 || all[0].Events[1].Event != store.EventModeDecided {
		t.Fatalf("t1 = %+v", all[0])
	}
	since, _ := s.Export(ctx, store.ExportFilter{Since: cut})
	if len(since) != 1 || since[0].ID != "t2" {
		t.Fatalf("since = %+v", since)
	}
	one, _ := s.Export(ctx, store.ExportFilter{RequestID: "t1"})
	if len(one) != 1 || one[0].ID != "t1" {
		t.Fatalf("one = %+v", one)
	}
	none, err := s.Export(ctx, store.ExportFilter{RequestID: "missing"})
	if err != nil || len(none) != 0 {
		t.Fatalf("none = %+v, %v", none, err)
	}
	// An export must never carry a token or its hash.
	for _, ex := range all {
		if strings.Contains(strings.ToLower(reflect.TypeOf(ex).String()), "token") {
			t.Fatal("exported type mentions tokens")
		}
	}
}

func TestEventAndStateNamesMatchTheDocs(t *testing.T) {
	for _, c := range [][2]string{
		{store.EventReceived, "received"}, {store.EventModeDecided, "mode_decided"}, {store.EventDrafted, "drafted"},
		{store.EventQueued, "queued"}, {store.EventApproved, "approved"}, {store.EventEdited, "edited"},
		{store.EventRejected, "rejected"}, {store.EventFailed, "failed"}, {store.EventDelivered, "delivered"},
		{store.StateSubmitted, "submitted"}, {store.StateWorking, "working"}, {store.StateInputRequired, "input-required"},
		{store.StateCompleted, "completed"}, {store.StateRejected, "rejected"}, {store.StateFailed, "failed"},
	} {
		if c[0] != c[1] {
			t.Errorf("constant = %q, want %q", c[0], c[1])
		}
	}
}
