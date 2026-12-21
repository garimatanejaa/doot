package pane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Incoming is a question on your own Doot that waits for you. It holds no
// draft: that is only on the owner page, behind your password.
type Incoming struct {
	ID       string    `json:"id"`
	Asker    string    `json:"asker"`
	Topic    string    `json:"topic"`
	Question string    `json:"question"`
	AskedAt  time.Time `json:"asked_at"`
}

// Watch returns a function that lists the questions waiting on your own Doot.
// The key goes only to ownerURL: redirects are not followed.
func Watch(ownerURL, key string) func(context.Context) ([]Incoming, error) {
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context) ([]Incoming, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(ownerURL, "/")+"/waiting.json", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("your own Doot is not answering")
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
		case http.StatusUnauthorized:
			return nil, errors.New("your own Doot did not accept the password")
		default:
			return nil, fmt.Errorf("your own Doot answered with status %d; it may need updating", resp.StatusCode)
		}
		var body struct {
			Waiting []Incoming `json:"waiting"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
			return nil, errors.New("your own Doot sent a reply that could not be read")
		}
		return body.Waiting, nil
	}
}
