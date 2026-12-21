package desk

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ListInput is the input of the list_colleagues tool.
type ListInput struct{}

// AskInput is the input of the ask_colleague tool.
type AskInput struct {
	Colleague   string `json:"colleague" jsonschema:"the colleague's id, from list_colleagues"`
	Topic       string `json:"topic" jsonschema:"one of that colleague's topics, from list_colleagues"`
	Question    string `json:"question" jsonschema:"the question, in plain words; at most 2000 characters. Send only what they need in order to answer"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"how long to wait if they must review the answer first, 0 to 120 (default 0: carry on with other work)"`
}

// CheckInput is the input of the check_answer tool.
type CheckInput struct {
	Ref         string `json:"ref,omitempty" jsonschema:"the ref from ask_colleague, such as q-abc123; leave it out to list open questions"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"how long to wait, 0 to 120 (default 0: check once)"`
}

// NewServer returns the MCP server an agent such as Claude Code runs over stdio.
func NewServer(d *Desk) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "doot", Version: "v0.1.0"}, nil)
	yes, no := true, false
	look := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &yes}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_colleagues",
		Description: "List the colleagues whose Doot agents you can ask, and the topics each one shares.",
		Annotations: look,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ ListInput) (*mcp.CallToolResult, any, error) {
		return d.Colleagues(ctx).tool(), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name: "ask_colleague",
		Description: "Send one question to one colleague's Doot agent. It answers only from notes they chose to share, and says which. " +
			"Some answers wait for the colleague's approval, and some questions wait for this person's yes: then you get a ref for check_answer.",
		// Not read-only: words leave this computer.
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &yes},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in AskInput) (*mcp.CallToolResult, any, error) {
		return d.Ask(ctx, in.Colleague, in.Topic, in.Question, seconds(in.WaitSeconds)).tool(), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "check_answer",
		Description: "Look again at a question you sent, by its ref. Without a ref, list the questions whose result you have not read.",
		Annotations: look,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in CheckInput) (*mcp.CallToolResult, any, error) {
		return d.Check(ctx, in.Ref, seconds(in.WaitSeconds)).tool(), nil, nil
	})
	return srv
}

func seconds(n int) time.Duration { return time.Duration(max(0, min(n, 120))) * time.Second }

func (r Reply) tool() *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: r.Text}}, IsError: r.Error}
}
