package agent

import (
	"context"
	"errors"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

type anthropicBackend struct {
	client    anthropic.Client
	model     anthropic.Model
	maxTokens int64
}

func newAnthropicBackend(o Options) *anthropicBackend {
	opts := []option.RequestOption{option.WithAPIKey(o.APIKey), option.WithMaxRetries(o.MaxRetries)}
	if o.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(o.BaseURL))
	}
	b := &anthropicBackend{
		client:    anthropic.NewClient(opts...),
		model:     anthropic.Model(o.Model),
		maxTokens: o.MaxTokens,
	}
	if b.model == "" {
		b.model = anthropic.ModelClaudeSonnet5_5
	}
	if b.maxTokens <= 0 {
		b.maxTokens = defaultMaxTokens
	}
	return b
}

func (b *anthropicBackend) start(system, question string, tools []toolDef) conversation {
	params := make([]anthropic.ToolUnionParam, 0, len(tools))
	for _, t := range tools {
		params = append(params, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: t.Properties, Required: t.Required},
		}})
	}
	if len(params) == 0 {
		params = nil
	}
	return &anthropicConv{
		b:        b,
		system:   system,
		tools:    params,
		messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(question))},
	}
}

type anthropicConv struct {
	b        *anthropicBackend
	system   string
	tools    []anthropic.ToolUnionParam
	messages []anthropic.MessageParam
}

func (c *anthropicConv) next(ctx context.Context, results []toolResult) (turn, error) {
	if len(results) > 0 {
		blocks := make([]anthropic.ContentBlockParamUnion, 0, len(results))
		for _, r := range results {
			blocks = append(blocks, anthropic.NewToolResultBlock(r.Call.ID, r.Text, r.IsError))
		}
		c.messages = append(c.messages, anthropic.NewUserMessage(blocks...))
	}
	msg, err := c.b.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     c.b.model,
		MaxTokens: c.b.maxTokens,
		System:    []anthropic.TextBlockParam{{Text: c.system}},
		Messages:  c.messages,
		Tools:     c.tools,
	})
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			return turn{}, &modelError{status: apiErr.StatusCode}
		}
		return turn{}, err
	}
	c.messages = append(c.messages, msg.ToParam())

	var t turn
	for _, block := range msg.Content {
		switch b := block.AsAny().(type) {
		case anthropic.TextBlock:
			t.Text += b.Text
		case anthropic.ToolUseBlock:
			t.Calls = append(t.Calls, toolCall{ID: b.ID, Name: b.Name, Input: b.Input})
		}
	}
	return t, nil
}
