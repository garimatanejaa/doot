package a2aserver_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/a2aserver"
)

// rawPost sends body to /invoke as a known caller (bearer token), optionally with no Content-Length.
func (r *rig) rawPost(t *testing.T, token string, body io.Reader, chunked bool) (*http.Response, string) {
	t.Helper()
	return postTo(t, r.srv, token, body, chunked)
}

func (r *exRig) rawPost(t *testing.T, token string, body io.Reader, chunked bool) (*http.Response, string) {
	t.Helper()
	return postTo(t, r.srv, token, body, chunked)
}

func postTo(t *testing.T, srv *httptest.Server, token string, body io.Reader, chunked bool) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/invoke", body)
	if err != nil {
		t.Fatal(err)
	}
	if chunked {
		req.ContentLength = -1
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", string(a2a.Version))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// sendBody builds a SendMessage request whose message has the given text parts.
func sendBody(t *testing.T, texts ...string) string {
	t.Helper()
	parts := make([]map[string]any, len(texts))
	for i, s := range texts {
		parts[i] = map[string]any{"text": s}
	}
	b, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "SendMessage",
		"params": map[string]any{"message": map[string]any{"messageId": "m1", "role": "ROLE_USER", "parts": parts}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLimitConstantsAreSane(t *testing.T) {
	if a2aserver.MaxRequestBytes < 4<<10 || a2aserver.MaxRequestBytes > 8<<20 {
		t.Fatalf("MaxRequestBytes = %d", a2aserver.MaxRequestBytes)
	}
	if a2aserver.MaxQuestionRunes < 100 || a2aserver.MaxQuestionRunes > 20000 {
		t.Fatalf("MaxQuestionRunes = %d", a2aserver.MaxQuestionRunes)
	}
	// A maximal question must fit inside the body limit even at 4 bytes per rune plus JSON overhead.
	if a2aserver.MaxQuestionRunes*4+1024 > a2aserver.MaxRequestBytes {
		t.Fatal("body limit is smaller than a maximal question")
	}
}

func TestOversizedBodyIsRefused(t *testing.T) {
	big := strings.Repeat(" ", a2aserver.MaxRequestBytes+1) + sendBody(t, "hi")

	t.Run("declared length", func(t *testing.T) {
		r := newRig(t)
		resp, _ := r.rawPost(t, knownToken, strings.NewReader(big), false)
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", resp.StatusCode)
		}
		if r.rec.count() != 0 {
			t.Fatal("executor ran")
		}
	})
	t.Run("chunked, no length", func(t *testing.T) {
		r := newRig(t)
		resp, _ := r.rawPost(t, knownToken, io.NopCloser(strings.NewReader(big)), true)
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", resp.StatusCode)
		}
		if r.rec.count() != 0 {
			t.Fatal("executor ran")
		}
	})
	// Auth comes first: an unknown caller learns nothing about size limits.
	t.Run("unauthenticated", func(t *testing.T) {
		r := newRig(t)
		resp, _ := r.rawPost(t, "wrong", strings.NewReader(big), false)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
	})
}

func TestBodyExactlyAtLimitIsAccepted(t *testing.T) {
	r := newRig(t)
	msg := sendBody(t, "hi")
	body := msg + strings.Repeat(" ", a2aserver.MaxRequestBytes-len(msg))
	if len(body) != a2aserver.MaxRequestBytes {
		t.Fatalf("test body is %d bytes", len(body))
	}
	resp, out := r.rawPost(t, knownToken, strings.NewReader(body), false)
	if resp.StatusCode != http.StatusOK || r.rec.count() != 1 {
		t.Fatalf("status=%d calls=%d body=%s", resp.StatusCode, r.rec.count(), out)
	}
}

func TestQuestionLengthLimit(t *testing.T) {
	max := a2aserver.MaxQuestionRunes
	cases := []struct {
		name  string
		texts []string
		ok    bool
	}{
		{"short", []string{"What is the status?"}, true},
		{"exactly max runes", []string{strings.Repeat("é", max)}, true}, // runes, not bytes
		{"one rune over", []string{strings.Repeat("é", max+1)}, false},
		{"parts are summed", []string{strings.Repeat("a", max/2+1), strings.Repeat("b", max/2+1)}, false},
		{"parts at limit", []string{strings.Repeat("a", max/2), strings.Repeat("b", max-max/2)}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			resp, out := r.rawPost(t, knownToken, strings.NewReader(sendBody(t, c.texts...)), false)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d: %s", resp.StatusCode, out)
			}
			if c.ok {
				if r.rec.count() != 1 {
					t.Fatalf("accepted question did not reach executor: %s", out)
				}
				return
			}
			if r.rec.count() != 0 {
				t.Fatal("over-long question reached the executor")
			}
			if !strings.Contains(out, `"error"`) {
				t.Fatalf("expected a JSON-RPC error: %s", out)
			}
			// The refusal must not echo the question back.
			if strings.Contains(out, c.texts[0][:20]) {
				t.Fatalf("error echoes the question: %s", out)
			}
		})
	}
}
