package a2aserver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const (
	// MaxRequestBytes is the largest request body /invoke will read.
	MaxRequestBytes = 1 << 20 // 1 MiB

	// MaxQuestionRunes is the longest question accepted, counted in characters
	// across all text parts of one message.
	MaxQuestionRunes = 2000
)

// limitBody refuses bodies over MaxRequestBytes with 413 before the A2A
// handler sees them. The body is read up to the limit even when the client
// sends no Content-Length (chunked), so the limit cannot be dodged.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequestBytes))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		next.ServeHTTP(w, r)
	})
}

// checkQuestion rejects a message whose text exceeds MaxQuestionRunes. The
// error does not repeat any of the text.
func checkQuestion(payload any) error {
	req, ok := payload.(*a2a.SendMessageRequest)
	if !ok || req == nil || req.Message == nil {
		return nil
	}
	total := 0
	for _, p := range req.Message.Parts {
		if p == nil {
			continue
		}
		total += utf8.RuneCountInString(p.Text())
		if total > MaxQuestionRunes {
			return fmt.Errorf("%w: question is longer than %d characters", a2a.ErrInvalidParams, MaxQuestionRunes)
		}
	}
	return nil
}
