package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/genai"
)

// defaultGeminiMaxTokens is higher than Anthropic's because Gemini's "thinking"
// tokens count against the output limit and a small limit can cut the answer off.
const defaultGeminiMaxTokens = 4096

const geminiAPIVersion = "v1beta"

type geminiBackend struct {
	client    *genai.Client
	model     string
	maxTokens int32
}

func newGeminiBackend(o Options) (*geminiBackend, error) {
	attempts := int32(o.MaxRetries) + 1
	client, err := genai.NewClient(context.Background(), &genai.ClientConfig{
		APIKey:  o.APIKey,
		Backend: genai.BackendGeminiAPI,
		HTTPOptions: genai.HTTPOptions{
			BaseURL: o.BaseURL, // empty means the SDK default (or GOOGLE_GEMINI_BASE_URL)
			// The SDK defaults to API version v1, where "-latest" aliases and many
			// current models do not exist (404). v1beta has them.
			APIVersion:   geminiAPIVersion,
			RetryOptions: &genai.HTTPRetryOptions{Attempts: &attempts},
		},
	})
	if err != nil {
		return nil, errors.New("agent: could not create the Gemini client")
	}
	b := &geminiBackend{client: client, model: o.Model, maxTokens: int32(o.MaxTokens)}
	if b.model == "" {
		b.model = DefaultGeminiModel
	}
	if b.maxTokens <= 0 {
		b.maxTokens = defaultGeminiMaxTokens
	}
	return b, nil
}

func (b *geminiBackend) start(system, question string, tools []toolDef) conversation {
	decls := make([]*genai.FunctionDeclaration, 0, len(tools))
	for _, t := range tools {
		schema := map[string]any{"type": "object", "properties": t.Properties}
		if len(t.Required) > 0 {
			schema["required"] = t.Required
		}
		decls = append(decls, &genai.FunctionDeclaration{Name: t.Name, Description: t.Description, ParametersJsonSchema: schema})
	}
	config := &genai.GenerateContentConfig{
		SystemInstruction: genai.NewContentFromText(system, genai.RoleUser),
		MaxOutputTokens:   b.maxTokens,
	}
	if len(decls) > 0 {
		config.Tools = []*genai.Tool{{FunctionDeclarations: decls}}
	}
	return &geminiConv{
		b:        b,
		config:   config,
		contents: []*genai.Content{genai.NewContentFromText(question, genai.RoleUser)},
	}
}

type geminiConv struct {
	b        *geminiBackend
	config   *genai.GenerateContentConfig
	contents []*genai.Content
}

func (c *geminiConv) next(ctx context.Context, results []toolResult) (turn, error) {
	if len(results) > 0 {
		parts := make([]*genai.Part, 0, len(results))
		for _, r := range results {
			key := "output"
			if r.IsError {
				key = "error"
			}
			p := genai.NewPartFromFunctionResponse(r.Call.Name, map[string]any{key: r.Text})
			p.FunctionResponse.ID = r.Call.ID
			parts = append(parts, p)
		}
		c.contents = append(c.contents, &genai.Content{Role: genai.RoleUser, Parts: parts})
	}
	resp, err := c.b.client.Models.GenerateContent(ctx, c.b.model, c.contents, c.config)
	if err != nil {
		var apiErr genai.APIError
		if errors.As(err, &apiErr) {
			return turn{}, &modelError{status: apiErr.Code, reason: plainReason(apiErr.Status)}
		}
		var apiErrPtr *genai.APIError
		if errors.As(err, &apiErrPtr) && apiErrPtr != nil {
			return turn{}, &modelError{status: apiErrPtr.Code, reason: plainReason(apiErrPtr.Status)}
		}
		return turn{}, err
	}
	if len(resp.Candidates) == 0 || resp.Candidates[0].Content == nil {
		return turn{}, nil // blocked or empty: no text, no calls
	}
	// Keep the model's own content in the history: it can carry signatures the
	// API expects to see again.
	content := resp.Candidates[0].Content
	c.contents = append(c.contents, content)

	var t turn
	var text strings.Builder
	for i, p := range content.Parts {
		if p == nil {
			continue
		}
		if p.FunctionCall != nil {
			fc := p.FunctionCall
			input, err := json.Marshal(fc.Args)
			if err != nil {
				return turn{}, errors.New("agent: bad tool arguments")
			}
			id := fc.ID
			if id == "" {
				id = fmt.Sprintf("call-%d", i)
			}
			t.Calls = append(t.Calls, toolCall{ID: id, Name: fc.Name, Input: input})
			continue
		}
		if p.Text != "" && !p.Thought {
			text.WriteString(p.Text)
		}
	}
	t.Text = text.String()
	return t, nil
}
