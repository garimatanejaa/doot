package a2aserver

import (
	"context"
	"encoding/json"
	"iter"
	"log/slog"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"doot/internal/agent"
	"doot/internal/policy"
	"doot/internal/redact"
	"doot/internal/store"
)

// skillKey is the message metadata key naming the topic being asked about.
const skillKey = "skill"

// Every refusal says exactly this, whatever the reason, so a caller cannot
// learn which topics exist or why a request was turned down.
const (
	refusalText = "This agent cannot answer that request."
	failureText = "The agent could not produce an answer. Please try again later."
	waitingText = "Waiting for the owner's approval."
	retryText   = "The answer could not be delivered just now. Ask again for an update shortly."
	doneText    = "Answer ready."
)

// Failure reason codes recorded in the audit trail.
const (
	reasonAudit     = "audit_unavailable"
	reasonRedaction = "redaction_failed"
)

// AuditLog records every request and each step it goes through. *store.SQLite
// satisfies it. The executor writes before it acts: a request is recorded before
// the model is called, and a reply is recorded before it is delivered, so an
// answer that could not be recorded is never sent.
type AuditLog interface {
	RecordRequest(ctx context.Context, r store.Request) error
	Apply(ctx context.Context, id, event, detail string, mutate func(*store.Request)) error
}

// executor runs the request flow for an authenticated caller: policy gate,
// then the agent (auto), the approval queue (ask) or a refusal (never).
type executor struct {
	gate      policy.Gate
	answerer  agent.Answerer
	approvals Approvals
	audit     AuditLog
	owner     string
}

func (e *executor) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		emit := func(ev a2a.Event) bool { return yield(ev, nil) }
		isNew := ec.StoredTask == nil
		id := string(ec.TaskID)
		started := false
		// start records a new task once. It runs before any model call, so a task
		// the store refuses (cap reached) costs no model call.
		start := func() bool {
			if !isNew || started {
				return true
			}
			started = true
			return emit(a2a.NewSubmittedTask(ec, ec.Message))
		}
		finish := func(state a2a.TaskState, text string) {
			emit(a2a.NewStatusUpdateEvent(ec, state, a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(text))))
		}
		// rec writes one audit row (and the matching change to the request).
		rec := func(event, detail string, mutate func(*store.Request)) bool {
			if err := e.audit.Apply(ctx, id, event, detail, mutate); err != nil {
				slog.Error("audit write failed", "event", event, "err", err)
				return false
			}
			return true
		}
		state := func(st string) func(*store.Request) { return func(r *store.Request) { r.State = st } }

		// refuse turns a new request down. The refusal is always safe, so a failure
		// to record it is logged, not acted on.
		refuse := func(reason string) {
			detail := `{"mode":"never"}`
			if reason != "" {
				detail = `{"mode":"never","reason":"` + reason + `"}`
			}
			rec(store.EventModeDecided, detail, func(r *store.Request) { r.Mode, r.State = "never", store.StateRejected })
			rec(store.EventDelivered, `{"state":"rejected"}`, nil)
			if start() {
				finish(a2a.TaskStateRejected, refusalText)
			}
		}
		// fail ends a request with a generic failure. Only a reason code is recorded,
		// never error text.
		fail := func(reason string) {
			rec(store.EventFailed, `{"reason":"`+reason+`"}`, state(store.StateFailed))
			if start() {
				finish(a2a.TaskStateFailed, failureText)
			}
		}
		// complete is the only way a task reaches the completed state. It attaches the
		// label (built here, not by the model), runs the output redactor over
		// everything the asker will see, and records the delivery first. It returns
		// "" once the answer is sent, or a failure reason: reasonRedaction if the
		// redactor failed, reasonAudit if the record could not be written. In both
		// cases nothing is sent. mutate adds request fields to that record.
		complete := func(text string, sources []agent.Source, approved bool, mutate func(*store.Request)) string {
			parts, meta, matched, err := labeledParts(e.owner, approved, text, sources)
			if err != nil {
				slog.Error("output redaction failed; answer not sent", "err", err)
				return reasonRedaction
			}
			body := parts[1].Text()
			inner := mutate
			mutate = func(r *store.Request) {
				if inner != nil {
					inner(r)
				}
				r.FinalText = body
			}
			counts := redact.Count(matched)
			if len(counts) > 0 {
				// Rule names and counts only, never the matched text.
				slog.Warn("output redactor replaced content", "rules", counts)
			}
			if !rec(store.EventDelivered, deliveredDetail(counts), mutate) {
				return reasonAudit
			}
			if !start() {
				return ""
			}
			art := a2a.NewArtifactEvent(ec, parts...)
			art.Artifact.Metadata = meta
			if emit(art) {
				finish(a2a.TaskStateCompleted, doneText)
			}
			return ""
		}

		// Identity comes only from authentication, never from the message.
		if ec.User == nil || !ec.User.Authenticated || ec.User.Name == "" {
			if start() {
				finish(a2a.TaskStateRejected, refusalText)
			}
			return
		}
		callerID := ec.User.Name

		// A follow-up on an interrupted task collects the owner's decision. What
		// the follow-up says is ignored: the outcome comes from the queue alone.
		if !isNew {
			out, err := e.approvals.Outcome(ctx, callerID, ec.TaskID)
			switch {
			case err != nil:
				finish(a2a.TaskStateRejected, refusalText)
			case out.State == OutcomeApproved:
				// The owner's decision is final, so an audit failure must not fail the
				// task: leave it open so the asker can collect again. A redactor
				// failure is not transient: the task fails and nothing is sent.
				switch reason := complete(out.Text, out.Sources, true, nil); reason {
				case "":
				case reasonAudit:
					finish(a2a.TaskStateInputRequired, retryText)
				default:
					fail(reason)
				}
			case out.State == OutcomeRejected:
				rec(store.EventDelivered, `{"state":"rejected"}`, nil)
				finish(a2a.TaskStateRejected, refusalText)
			default:
				finish(a2a.TaskStateInputRequired, waitingText)
			}
			return
		}

		topic, question, ok := parseRequest(ec.Message)
		if err := e.audit.RecordRequest(ctx, store.Request{
			ID: id, CallerID: callerID, Topic: topic, Question: question, State: store.StateSubmitted,
		}); err != nil {
			slog.Error("could not record the request", "err", err)
			fail("audit_unavailable")
			return
		}
		if !ok {
			refuse("invalid_request")
			return
		}
		mode, err := e.gate.Decide(ctx, callerID, topic)
		if err != nil {
			slog.Error("policy gate failed", "err", err)
			refuse("policy_error")
			return
		}

		decided := func(m policy.Mode) bool {
			return rec(store.EventModeDecided, `{"mode":"`+string(m)+`"}`,
				func(r *store.Request) { r.Mode, r.State = string(m), store.StateWorking })
		}
		// draft asks the agent and records the result before anything uses it.
		draft := func() (agent.Answer, bool) {
			if !start() {
				return agent.Answer{}, false
			}
			ans, err := e.answerer.Answer(ctx, topic, question)
			if err != nil {
				slog.Error("answer failed", "topic", topic, "err", err)
				fail("agent_error")
				return agent.Answer{}, false
			}
			if !rec(store.EventDrafted, draftedDetail(ans.Sources), func(r *store.Request) {
				r.DraftText = ans.Text
				r.DraftSources = toStoreSources(ans.Sources)
			}) {
				fail("audit_unavailable")
				return agent.Answer{}, false
			}
			return ans, true
		}

		switch mode {
		case policy.ModeAuto:
			if !decided(mode) {
				fail("audit_unavailable")
				return
			}
			ans, ok := draft()
			if !ok {
				return
			}
			if reason := complete(ans.Text, ans.Sources, false, state(store.StateCompleted)); reason != "" {
				fail(reason)
			}

		case policy.ModeAsk:
			// Draft now, but never wait for the owner: park the draft and hand the
			// asker an input-required task they can poll with a follow-up.
			if !decided(mode) {
				fail("audit_unavailable")
				return
			}
			ans, ok := draft()
			if !ok {
				return
			}
			if !rec(store.EventQueued, "{}", state(store.StateInputRequired)) {
				fail("audit_unavailable")
				return
			}
			if err := e.approvals.Submit(ctx, Pending{
				TaskID: ec.TaskID, CallerID: callerID, Topic: topic, Question: question, Draft: ans,
			}); err != nil {
				slog.Error("could not queue draft", "err", err)
				fail("queue_unavailable")
				return
			}
			finish(a2a.TaskStateInputRequired, waitingText)

		default: // never, or anything unexpected
			refuse("")
		}
	}
}

func toStoreSources(in []agent.Source) []store.Source {
	out := make([]store.Source, 0, len(in))
	for _, s := range in {
		out = append(out, store.Source{Path: s.Path, UpdatedAt: s.UpdatedAt,
			Superseded: s.Superseded, SupersededBy: s.SupersededBy, ReviewBy: s.ReviewBy})
	}
	return out
}

// draftedDetail is the audit detail for a draft: which notes it used, not its
// text. Paths pass the output redactor too, so the audit trail never holds a
// secret that happened to be in a file name.
func draftedDetail(sources []agent.Source) string {
	srcs := toStoreSources(sources)
	for i := range srcs {
		clean, _, err := redact.Scrub(srcs[i].Path)
		if err != nil {
			clean = "[redacted:unreadable]"
		}
		srcs[i].Path = clean
	}
	b, err := json.Marshal(map[string]any{"grounded": len(sources) > 0, "sources": srcs})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// deliveredDetail is the audit detail for a completed delivery. When the output
// redactor replaced anything it adds rule names and counts, never the text.
func deliveredDetail(counts map[string]int) string {
	if len(counts) == 0 {
		return `{"state":"completed"}`
	}
	b, err := json.Marshal(map[string]any{"state": "completed", "redactions": counts})
	if err != nil {
		return `{"state":"completed"}`
	}
	return string(b)
}

// Cancel implements a2asrv.AgentExecutor.
func (e *executor) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

// parseRequest reads the topic from message metadata and the question from the
// text parts. The topic is never taken from the question text (rule 3).
func parseRequest(m *a2a.Message) (topic, question string, ok bool) {
	if m == nil {
		return "", "", false
	}
	topic, _ = m.Metadata[skillKey].(string)
	var parts []string
	for _, p := range m.Parts {
		if p != nil {
			if t := p.Text(); t != "" {
				parts = append(parts, t)
			}
		}
	}
	question = strings.TrimSpace(strings.Join(parts, "\n"))
	return topic, question, topic != "" && question != ""
}
