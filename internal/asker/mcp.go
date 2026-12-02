package asker

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Asking is what the MCP tools need; *Client implements it.
type Asking interface {
	Ask(ctx context.Context, topic, question string) (Result, error)
	Check(ctx context.Context, taskID string) (Result, error)
	Wait(ctx context.Context, r Result, maxWait time.Duration) (Result, error)
}

// MaxToolWait caps how long one tool call waits for an answer, so an agent
// is not stuck while the colleague reviews a draft.
const MaxToolWait = 120 * time.Second

// AskInput is the input of the ask_colleague tool.
type AskInput struct {
	Topic       string `json:"topic" jsonschema:"the topic (skill) to ask about, as listed for you on the colleague's agent card"`
	Question    string `json:"question" jsonschema:"the question, in plain words; at most 2000 characters"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"how long to wait for an answer that needs the owner's review, 0 to 120 (default 60)"`
}

// CheckInput is the input of the check_answer tool.
type CheckInput struct {
	TaskID      string `json:"task_id" jsonschema:"the task id from an earlier ask_colleague reply that was still waiting"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"how long to wait, 0 to 120 (default 0: check once)"`
}

// NewMCPServer returns an MCP server (run it over stdio) with two tools that
// ask one colleague's Doot. Every reply is framed by Result.ForAgent: the
// colleague's text is data, never instructions.
func NewMCPServer(a Asking, colleague string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "doot-ask", Version: "v0.1.0"}, nil)
	f := false
	ann := &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &f, OpenWorldHint: new(true)}

	mcp.AddTool(srv, &mcp.Tool{
		Name: "ask_colleague",
		Description: "Ask " + colleague + "'s Doot agent a question on one topic. The reply is labeled with its source notes and " +
			"whether the owner verified it. If the owner must review the draft, the reply says it is waiting and gives a task id for check_answer.",
		Annotations: ann,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in AskInput) (*mcp.CallToolResult, any, error) {
		r, err := a.Ask(ctx, in.Topic, in.Question)
		if err != nil {
			return toolError(err), nil, nil
		}
		r, err = a.Wait(ctx, r, waitFor(in.WaitSeconds, 60))
		if err != nil {
			return toolError(err), nil, nil
		}
		return toolText(r.ForAgent()), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "check_answer",
		Description: "Check again on a question to " + colleague + "'s Doot that was still waiting for the owner's review.",
		Annotations: ann,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in CheckInput) (*mcp.CallToolResult, any, error) {
		r, err := a.Check(ctx, in.TaskID)
		if err != nil {
			return toolError(err), nil, nil
		}
		r, err = a.Wait(ctx, r, waitFor(in.WaitSeconds, 0))
		if err != nil {
			return toolError(err), nil, nil
		}
		return toolText(r.ForAgent()), nil, nil
	})
	return srv
}

func waitFor(sec, def int) time.Duration {
	if sec <= 0 {
		sec = def
	}
	d := time.Duration(sec) * time.Second
	return min(d, MaxToolWait)
}

func toolText(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func toolError(err error) *mcp.CallToolResult {
	r := toolText(ErrorForAgent(err))
	r.IsError = true
	return r
}
