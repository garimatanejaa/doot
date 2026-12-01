package approval_test

import (
	"encoding/json"
	"strings"
	"testing"

	"doot/internal/approval"
)

func TestContentIsOptIn(t *testing.T) {
	h := newHook(t)
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Details = true }))
	_ = q.Submit(ctx, sensitiveItem("t1"))
	body := h.waitFor(t, 1)[0].body
	if strings.Contains(body, "SECRET-QUESTION") || strings.Contains(body, "SECRET-DRAFT") {
		t.Fatalf("content sent without opting in: %q", body)
	}
}

func TestContentIncludesQuestionAndDraft(t *testing.T) {
	h := newHook(t)
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Details, o.Content = true, true }))
	_ = q.Submit(ctx, sensitiveItem("t1"))
	p := h.waitFor(t, 1)[0]
	for _, want := range []string{"Bob Colleague", "decisions", "Question: What are the salary bands? SECRET-QUESTION",
		"Draft: SECRET-DRAFT: 120k", ownerURL + "/request/t1"} {
		if !strings.Contains(p.body, want) {
			t.Errorf("ping lacks %q: %q", want, p.body)
		}
	}
	// Headers stay content-free: only the body carries it.
	for k, vs := range p.header {
		for _, v := range vs {
			if strings.Contains(v, "SECRET") {
				t.Errorf("header %s leaks content: %q", k, v)
			}
		}
	}
}

func TestContentIsRedactedAndBounded(t *testing.T) {
	h := newHook(t)
	key := "AKIA" + "IOSFODNN7EXAMPLE"
	it := item("t1")
	it.Question = "Which key? " + key + "\x07 @everyone"
	it.DraftText = "Use " + key + ". " + strings.Repeat("long ", 2000)
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Content = true }))
	_ = q.Submit(ctx, it)
	body := h.waitFor(t, 1)[0].body
	if strings.Contains(body, key) {
		t.Fatalf("secret in ping: %q", body)
	}
	if !strings.Contains(body, "[redacted:aws_key]") {
		t.Fatalf("no redaction marker: %q", body)
	}
	if strings.Contains(body, "\x07") || strings.Contains(body, "@everyone") {
		t.Fatalf("control character or mention survived: %q", body)
	}
	if len(body) > 3000 {
		t.Fatalf("ping is %d bytes", len(body))
	}
}

func TestContentHiddenWhenRedactorFails(t *testing.T) {
	h := newHook(t)
	it := item("t1")
	it.Question = "bad \xff bytes SECRET-QUESTION"
	it.DraftText = "fine draft"
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Content = true }))
	_ = q.Submit(ctx, it)
	body := h.waitFor(t, 1)[0].body
	if strings.Contains(body, "SECRET-QUESTION") {
		t.Fatalf("unscrubbed text sent: %q", body)
	}
	if !strings.Contains(body, "Question: [hidden]") || !strings.Contains(body, "Draft: fine draft") {
		t.Fatalf("body = %q", body)
	}
}

func TestContentInJSONFormat(t *testing.T) {
	h := newHook(t)
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Content, o.Format = true, "json" }))
	_ = q.Submit(ctx, sensitiveItem("t1"))
	var m map[string]string
	if err := json.Unmarshal([]byte(h.waitFor(t, 1)[0].body), &m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m["content"], "SECRET-DRAFT") {
		t.Fatalf("content = %q", m["content"])
	}
}

func TestDigestNeverIncludesContent(t *testing.T) {
	h := newHook(t)
	h.delay = 60e6 // hold the first ping so the next two become a digest
	q := queueWith(t, notifier(t, h, func(o *approval.NotifierOptions) { o.Content = true }))
	_ = q.Submit(ctx, sensitiveItem("t1"))
	h.waitFor(t, 1)
	_ = q.Submit(ctx, sensitiveItem("t2"))
	_ = q.Submit(ctx, sensitiveItem("t3"))
	posts := h.waitFor(t, 2)
	if d := posts[1].body; strings.Contains(d, "SECRET") || !strings.Contains(d, "2 new requests") {
		t.Fatalf("digest = %q", d)
	}
}
