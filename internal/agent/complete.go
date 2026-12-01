package agent

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Completer makes one tool-less model call: a system prompt and a text in, a
// text out. Session cards use it for the opt-in model summary (task 16). It
// has no tools at all, so the model can only return text.
type Completer struct {
	backend backend
	timeout time.Duration
}

// NewCompleter uses Options' Provider, APIKey, BaseURL, Model, MaxTokens,
// MaxRetries and Timeout; Topics and MaxTurns are ignored.
func NewCompleter(o Options) (*Completer, error) {
	if o.APIKey == "" {
		return nil, errors.New("agent: an API key is required")
	}
	c := &Completer{timeout: o.Timeout}
	if c.timeout <= 0 {
		c.timeout = DefaultTimeout
	}
	switch o.Provider {
	case "", ProviderAnthropic:
		c.backend = newAnthropicBackend(o)
	case ProviderGemini:
		b, err := newGeminiBackend(o)
		if err != nil {
			return nil, err
		}
		c.backend = b
	default:
		return nil, errors.New("agent: unknown model provider")
	}
	return c, nil
}

// Complete returns the model's text. Errors are reduced to a status code, as
// for Answer, so they never repeat the input.
func (c *Completer) Complete(ctx context.Context, system, text string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	t, err := c.backend.start(system, text, nil).next(ctx, nil)
	if err != nil {
		return "", sanitize(ctx, err)
	}
	return strings.TrimSpace(t.Text), nil
}
