package a2aserver

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// DefaultRatePerHour is how many new questions one caller may ask per hour
// when Options.RatePerHour is unset. cmd/doot normally passes DOOT_RATE_PER_HOUR.
const DefaultRatePerHour = 30

const rateWindow = time.Hour

// rateLimiter is a per-caller sliding window. Requests refused by the limiter
// are not recorded, so hammering while limited cannot extend the lockout.
type rateLimiter struct {
	mu    sync.Mutex
	limit int
	now   func() time.Time
	hits  map[string][]time.Time
}

func newRateLimiter(limit int, now func() time.Time) *rateLimiter {
	return &rateLimiter{limit: limit, now: now, hits: map[string][]time.Time{}}
}

// allow records a request for id, or returns how long until one slot frees up.
func (l *rateLimiter) allow(id string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	kept := l.hits[id][:0]
	for _, t := range l.hits[id] {
		if now.Sub(t) < rateWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.hits[id] = kept
		return false, kept[0].Add(rateWindow).Sub(now)
	}
	l.hits[id] = append(kept, now)
	return true, 0
}

// rateLimit limits new questions (a SendMessage that does not continue an
// existing task) per authenticated caller. Polling and follow-ups are free,
// since that is how an asker collects an answer. It must run after
// authenticate and limitBody.
func rateLimit(l *rateLimiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		if startsNewQuestion(body) {
			caller, ok := CallerFromContext(r.Context())
			if !ok {
				deny(w, "no_caller")
				return
			}
			if allowed, wait := l.allow(caller.ID); !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// startsNewQuestion reports whether body is a message that does not continue an
// existing task. It decodes the way the A2A SDK does, into the same types in the
// same two steps, so a body cannot look like a follow-up here and like a new
// question there. (With a key given twice, for example, both use the same one.)
// A body it cannot read counts as a question: the SDK refuses it anyway.
func startsNewQuestion(body []byte) bool {
	var call struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &call); err != nil {
		return true
	}
	if call.Method != "SendMessage" && call.Method != "SendStreamingMessage" {
		return false
	}
	var req a2a.SendMessageRequest
	if err := json.Unmarshal(call.Params, &req); err != nil || req.Message == nil {
		return true
	}
	return req.Message.TaskID == ""
}
