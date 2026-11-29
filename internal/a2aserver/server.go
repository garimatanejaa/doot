// Package a2aserver is the A2A executor, the agent card and the bearer-token
// auth middleware, built on the official A2A Go SDK
// (github.com/a2aproject/a2a-go/v2).
//
// POST /invoke requires a bearer token that belongs to a known, unrevoked
// caller. Until the policy task lands the default executor rejects every
// task, so nothing is answered (default deny, hard rule 1).
package a2aserver

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"doot/internal/agent"
	"doot/internal/policy"
)

// invokePath is where the JSON-RPC endpoint is mounted.
const invokePath = "/invoke"

// Options configures the server. PublicURL is the externally reachable base
// URL (scheme and host, optional path prefix) that the agent card advertises.
type Options struct {
	Name        string
	Description string
	Version     string
	PublicURL   string

	// Callers authenticates bearer tokens. Required: with no way to identify
	// callers the server refuses to start rather than letting anyone in.
	Callers CallerLookup
	// Executor handles authenticated tasks. Nil means: if Gate, Answerer and
	// Approvals are all set, the real request flow; if none is set, reject
	// every task. Setting only some of them is an error.
	Executor a2asrv.AgentExecutor

	// OwnerName is shown in every answer label ("From <owner>'s agent"). Required.
	OwnerName string
	// RatePerHour limits new questions per caller per hour; 0 means DefaultRatePerHour.
	RatePerHour int
	// TaskTTL and MaxTasksPerCaller bound the in-memory task store; 0 means the defaults.
	TaskTTL           time.Duration
	MaxTasksPerCaller int
	// Now is the clock, for tests; nil means time.Now.
	Now func() time.Time

	Gate      policy.Gate
	Answerer  agent.Answerer
	Approvals Approvals
	// Audit records every request and each step. Required with the real executor:
	// without a trail the server refuses to start.
	Audit AuditLog
	// Home, when set, serves the public home page: it answers "GET /" and "GET /_next/...",
	// and nothing else. Nil means "/" is a 404, as before.
	Home http.Handler
	// Skills, when set, enables the extended agent card: each authenticated
	// caller sees only the topics they may ask about, as skills.
	Skills SkillSource
}

// SkillSource lists the topics a caller may ask about. policy.CallerGate does.
type SkillSource interface {
	AllowedTopics(ctx context.Context, callerID string) ([]policy.Skill, error)
}

// New returns the HTTP handler serving the public agent card at
// /.well-known/agent-card.json and the A2A JSON-RPC endpoint at /invoke.
// Every other path is 404.
func New(o Options) (http.Handler, error) {
	base, err := validate(o)
	if err != nil {
		return nil, err
	}

	card := &a2a.AgentCard{
		Name:        o.Name,
		Description: o.Description,
		Version:     o.Version,
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(base+invokePath, a2a.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		// The public card lists no skills: topic names are only for callers
		// the owner has approved (hard rule 1, task 5).
		Skills: []a2a.AgentSkill{},
	}

	now := o.Now
	if now == nil {
		now = time.Now
	}
	rate, ttl, maxTasks := o.RatePerHour, o.TaskTTL, o.MaxTasksPerCaller
	if rate == 0 {
		rate = DefaultRatePerHour
	}
	if ttl == 0 {
		ttl = DefaultTaskTTL
	}
	if maxTasks == 0 {
		maxTasks = DefaultMaxTasksPerCaller
	}

	exec := o.Executor
	if exec == nil {
		exec = rejectAll()
		if o.Gate != nil {
			exec = &executor{gate: o.Gate, answerer: o.Answerer, approvals: o.Approvals, audit: o.Audit, owner: o.OwnerName}
		}
	}
	tasks := newBoundedStore(ttl, maxTasks, now, a2asrv.NewTaskStoreAuthenticator())
	opts := []a2asrv.RequestHandlerOption{
		a2asrv.WithCallInterceptors(callerInterceptor{room: tasks.hasRoom}),
		// Tasks belong to the caller who created them; others cannot read or resume them.
		a2asrv.WithTaskStore(tasks),
	}
	if o.Skills != nil {
		card.Capabilities.ExtendedAgentCard = true
		opts = append(opts, a2asrv.WithExtendedAgentCardProducer(extendedCard(card, o.Skills)))
	}
	handler := a2asrv.NewHandler(exec, opts...)
	mux := http.NewServeMux()
	mux.Handle("POST "+invokePath, authenticate(o.Callers, limitBody(rateLimit(newRateLimiter(rate, now), a2asrv.NewJSONRPCHandler(handler)))))
	if o.Home != nil {
		mux.Handle("GET /{$}", o.Home)
		mux.Handle("GET /_next/{path...}", o.Home)
	}
	mux.Handle("GET "+a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	return mux, nil
}

// validate checks the options and returns the public URL without a trailing slash.
func validate(o Options) (string, error) {
	if strings.TrimSpace(o.Name) == "" {
		return "", errors.New("a2aserver: name is required")
	}
	if o.Callers == nil {
		return "", errors.New("a2aserver: a caller lookup is required")
	}
	if !validOwnerName(o.OwnerName) {
		return "", errors.New("a2aserver: owner name is required (1 to 64 characters, one line, no control characters)")
	}
	if o.RatePerHour < 0 || o.TaskTTL < 0 || o.MaxTasksPerCaller < 0 {
		return "", errors.New("a2aserver: rate, task lifetime and task cap must not be negative")
	}
	if o.Executor == nil && (o.Gate != nil || o.Answerer != nil || o.Approvals != nil) &&
		(o.Gate == nil || o.Answerer == nil || o.Approvals == nil || o.Audit == nil) {
		return "", errors.New("a2aserver: gate, answerer, approvals and audit log must all be set together")
	}
	u, err := url.Parse(o.PublicURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("a2aserver: public URL must be an http or https URL with a host")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("a2aserver: public URL must not contain credentials, a query or a fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// rejectAll is the placeholder executor: it records the task and rejects it
// without reading any notes.
func rejectAll() a2asrv.AgentExecutor {
	return a2asrv.AgentExecutorFunc(func(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			if ec.StoredTask == nil {
				if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
			}
			refusal := a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("This agent is not answering questions."))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateRejected, refusal), nil)
		}
	})
}

// extendedCard builds the per-caller card: the public card plus, as skills,
// only the topics this caller may ask about. A lookup failure shows nothing.
func extendedCard(public *a2a.AgentCard, skills SkillSource) a2asrv.ExtendedAgentCardProducerFn {
	return func(ctx context.Context, _ *a2a.GetExtendedAgentCardRequest) (*a2a.AgentCard, error) {
		caller, ok := CallerFromContext(ctx)
		if !ok {
			return nil, a2a.ErrUnauthenticated
		}
		allowed, err := skills.AllowedTopics(ctx, caller.ID)
		if err != nil {
			return nil, errors.New("a2aserver: could not list topics")
		}
		card := *public
		card.Skills = make([]a2a.AgentSkill, 0, len(allowed))
		for _, s := range allowed {
			card.Skills = append(card.Skills, a2a.AgentSkill{
				ID:          s.Topic,
				Name:        s.Topic,
				Description: s.Description,
				Tags:        []string{s.Topic},
			})
		}
		return &card, nil
	}
}
