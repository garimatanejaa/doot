package approval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"doot/internal/redact"
)

// Notifier is told when a draft starts waiting for the owner. Notify must not
// block and must not fail: a broken notification channel can never hold up or
// reject an asker's request.
type Notifier interface {
	Notify(it Item)
}

// SetNotifier sets who is told about new items. Call it before serving.
func (q *Queue) SetNotifier(n Notifier) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.notifier = n
}

// NotifierOptions configures a WebhookNotifier.
type NotifierOptions struct {
	// URL receives the pings. It is a secret (Slack and Discord put the key in
	// the path) and is never logged or echoed in errors. https, or http for localhost.
	URL string
	// OwnerURL is the base URL of the owner's page, used for the link in the ping.
	OwnerURL string
	// Format is "text" (default; plain body with Title and Click headers, as ntfy
	// reads them) or "json" ({"text": msg, "content": msg} for Slack, Mattermost
	// and Discord).
	Format string
	// Details adds the asker's name and the topic to the ping.
	Details bool
	// Content adds the question and the draft to a single-request ping (never to
	// a digest). Both pass the output redactor, lose control characters and
	// @-mentions, and are shortened; text the redactor cannot check is replaced
	// by "[hidden]". Off by default: the webhook service then holds note content.
	Content bool
	// Callers resolves the asker's name when Details is on.
	Callers Callers

	Attempts int           // tries per ping, default 3
	Backoff  time.Duration // first retry delay, doubled each time, default 2s
	MinGap   time.Duration // minimum time between pings; bursts become one digest, default 1m
	Timeout  time.Duration // per request, default 10s
}

// WebhookNotifier sends a short ping to a webhook when an item arrives. A
// single worker sends them, so a burst of requests becomes one digest rather
// than a flood on the owner's phone.
type WebhookNotifier struct {
	url      string
	host     string // for logs; the URL itself is never logged
	ownerURL string
	json     bool
	details  bool
	content  bool
	callers  Callers
	attempts int
	backoff  time.Duration
	minGap   time.Duration
	client   *http.Client

	mu     sync.Mutex
	count  int  // items not yet announced
	first  Item // the first of them
	closed bool

	kick chan struct{}
	done chan struct{}
	once sync.Once
	wg   sync.WaitGroup
}

var _ Notifier = (*WebhookNotifier)(nil)

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// NewWebhookNotifier validates o and starts the sender. Errors never repeat the URL.
func NewWebhookNotifier(o NotifierOptions) (*WebhookNotifier, error) {
	u, err := url.Parse(o.URL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") ||
		(u.Scheme == "http" && !isLoopbackHost(u.Hostname())) {
		return nil, errors.New("approval: notification URL must be https (http only for localhost), with a host and no credentials")
	}
	ou, err := url.Parse(o.OwnerURL)
	if err != nil || ou.Host == "" || ou.User != nil || ou.RawQuery != "" || ou.Fragment != "" ||
		(ou.Scheme != "https" && ou.Scheme != "http") {
		return nil, errors.New("approval: owner page URL must be an http(s) URL with a host and no credentials, query or fragment")
	}
	if o.Callers == nil {
		return nil, errors.New("approval: a caller lookup is required")
	}
	if o.Attempts < 0 || o.Backoff < 0 || o.MinGap < 0 || o.Timeout < 0 {
		return nil, errors.New("approval: notification timings must not be negative")
	}
	switch o.Format {
	case "", "text", "json":
	default:
		return nil, errors.New("approval: notification format must be text or json")
	}
	n := &WebhookNotifier{
		url: o.URL, host: u.Host, ownerURL: strings.TrimRight(ou.String(), "/"),
		json: o.Format == "json", details: o.Details, content: o.Content, callers: o.Callers,
		attempts: o.Attempts, backoff: o.Backoff, minGap: o.MinGap,
		kick: make(chan struct{}, 1), done: make(chan struct{}),
	}
	if n.attempts == 0 {
		n.attempts = 3
	}
	if n.backoff == 0 {
		n.backoff = 2 * time.Second
	}
	if n.minGap == 0 {
		n.minGap = time.Minute
	}
	timeout := o.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	n.client = &http.Client{
		Timeout: timeout,
		// A redirect could point the ping somewhere the owner never chose.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	n.wg.Add(1)
	go n.run()
	return n, nil
}

// Notify records that an item is waiting and returns at once.
func (n *WebhookNotifier) Notify(it Item) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	if n.count == 0 {
		n.first = it
	}
	n.count++
	n.mu.Unlock()
	select {
	case n.kick <- struct{}{}:
	default:
	}
}

// Close stops the sender. Pings still pending are dropped. It is safe to call twice.
func (n *WebhookNotifier) Close() {
	n.once.Do(func() {
		n.mu.Lock()
		n.closed = true
		n.mu.Unlock()
		close(n.done)
	})
	n.wg.Wait()
}

func (n *WebhookNotifier) run() {
	defer n.wg.Done()
	for {
		select {
		case <-n.done:
			return
		case <-n.kick:
		}
		n.mu.Lock()
		count, first := n.count, n.first
		n.count, n.first = 0, Item{}
		n.mu.Unlock()
		if count == 0 {
			continue
		}
		if !n.send(count, first) {
			// Keep them so the next ping covers them too.
			n.mu.Lock()
			n.count += count
			if n.first.ID == "" {
				n.first = first
			}
			n.mu.Unlock()
		}
		select {
		case <-time.After(n.minGap):
		case <-n.done:
			return
		}
	}
}

// clean keeps a short, plain version of a name or topic for a message: letters,
// digits, spaces and a few safe marks, so nothing in it can become markup, a
// mention or a link in the receiving app.
func clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == ' ', r == '-', r == '_', r == '.', r == '\'':
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if r := []rune(out); len(r) > 40 {
		out = string(r[:40])
	}
	return out
}

func (n *WebhookNotifier) message(count int, first Item) (msg, link string) {
	if count > 1 {
		link = n.ownerURL + "/"
		return fmt.Sprintf("%d new requests are waiting for your approval. Review: %s", count, link), link
	}
	link = n.ownerURL + "/request/" + first.ID
	msg = "A request is waiting for your approval."
	if n.details {
		name := first.CallerID
		if c, err := n.callers.CallerByID(context.Background(), first.CallerID); err == nil && c.Name != "" {
			name = c.Name
		}
		msg += fmt.Sprintf(" From %s about %s.", clean(name), clean(first.Topic))
	}
	msg += " Review: " + link
	if n.content {
		msg += "\n\nQuestion: " + contentText(first.Question, maxQuestionRunes) +
			"\n\nDraft: " + contentText(first.DraftText, maxDraftRunes)
	}
	return msg, link
}

// Bounds for content in a ping, well under ntfy's 4096-byte message limit.
const (
	maxQuestionRunes = 300
	maxDraftRunes    = 1200
)

// contentText prepares question or draft text for a ping: it passes the output
// redactor (anything it cannot check is hidden), loses control characters
// other than newlines and @-mentions, and is cut to max runes.
func contentText(s string, max int) string {
	clean, _, err := redact.Scrub(s)
	if err != nil {
		return "[hidden]"
	}
	clean = strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, clean)
	clean = strings.ReplaceAll(clean, "@", "(at)")
	clean = strings.TrimSpace(clean)
	if r := []rune(clean); len(r) > max {
		clean = string(r[:max]) + "…"
	}
	if clean == "" {
		return "(empty)"
	}
	return clean
}

// send makes up to n.attempts tries. It reports whether the ping was accepted.
// Only a fixed message and the host are logged, never the URL or any error text
// (Go's network errors repeat the URL).
func (n *WebhookNotifier) send(count int, first Item) bool {
	msg, link := n.message(count, first)
	var body []byte
	contentType := "text/plain; charset=utf-8"
	if n.json {
		body, _ = json.Marshal(map[string]string{"text": msg, "content": msg})
		contentType = "application/json"
	} else {
		body = []byte(msg)
	}

	status := 0
	delay := n.backoff
	for attempt := 1; attempt <= n.attempts; attempt++ {
		status = n.post(body, contentType, link)
		if status >= 200 && status < 300 {
			return true
		}
		retryable := status == 0 || status == http.StatusTooManyRequests || status >= 500
		if !retryable || attempt == n.attempts {
			break
		}
		select {
		case <-time.After(delay):
			delay *= 2
		case <-n.done:
			return false
		}
	}
	slog.Warn("notification failed", "host", n.host, "status", status)
	return false
}

// post returns the HTTP status, or 0 for a network failure.
func (n *WebhookNotifier) post(body []byte, contentType, link string) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-n.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", contentType)
	if !n.json {
		req.Header.Set("Title", "Doot: approval needed")
		req.Header.Set("Click", link)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode
}
