package sigv1_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"doot/internal/sigv1"
)

func signed(t *testing.T, priv ed25519.PrivateKey, body string, at time.Time) *http.Request {
	t.Helper()
	r, _ := http.NewRequest("POST", "https://doot.example.com/invoke", bytes.NewBufferString(body))
	if err := sigv1.Sign(r, "c_0123456789abcdef", priv, at); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSignAndVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	r := signed(t, priv, `{"q":1}`, now)
	// Sign keeps the body readable.
	if b, _ := io.ReadAll(r.Body); string(b) != `{"q":1}` {
		t.Fatalf("body = %q", b)
	}
	h, err := sigv1.Parse(r.Header)
	if err != nil || h.CallerID != "c_0123456789abcdef" {
		t.Fatalf("%+v %v", h, err)
	}
	if err := h.Verify(pub, "POST", "doot.example.com", "/invoke", []byte(`{"q":1}`), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	other, _, _ := ed25519.GenerateKey(rand.Reader)
	for name, tc := range map[string]struct {
		pub    ed25519.PublicKey
		method string
		host   string
		path   string
		body   string
		now    time.Time
		want   error
	}{
		"other key":    {other, "POST", "doot.example.com", "/invoke", `{"q":1}`, now, sigv1.ErrBadSignature},
		"body changed": {pub, "POST", "doot.example.com", "/invoke", `{"q":2}`, now, sigv1.ErrBadSignature},
		"other host":   {pub, "POST", "evil.example.com", "/invoke", `{"q":1}`, now, sigv1.ErrBadSignature},
		"other path":   {pub, "POST", "doot.example.com", "/x", `{"q":1}`, now, sigv1.ErrBadSignature},
		"other method": {pub, "PUT", "doot.example.com", "/invoke", `{"q":1}`, now, sigv1.ErrBadSignature},
		"too old":      {pub, "POST", "doot.example.com", "/invoke", `{"q":1}`, now.Add(6 * time.Minute), sigv1.ErrStale},
		"from future":  {pub, "POST", "doot.example.com", "/invoke", `{"q":1}`, now.Add(-6 * time.Minute), sigv1.ErrStale},
		"short key":    {pub[:10], "POST", "doot.example.com", "/invoke", `{"q":1}`, now, sigv1.ErrBadSignature},
	} {
		if err := h.Verify(tc.pub, tc.method, tc.host, tc.path, []byte(tc.body), tc.now); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}

	// Two signatures never share a nonce.
	h2, _ := sigv1.Parse(signed(t, priv, `{"q":1}`, now).Header)
	if h2.Nonce == h.Nonce {
		t.Fatal("nonce reused")
	}
}

func TestParseRejectsMalformedHeaders(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	good := signed(t, priv, "x", time.Now()).Header
	for name, mut := range map[string]func(h http.Header){
		"no caller":       func(h http.Header) { h.Del(sigv1.HeaderCaller) },
		"bad caller":      func(h http.Header) { h.Set(sigv1.HeaderCaller, "c_../x") },
		"bad timestamp":   func(h http.Header) { h.Set(sigv1.HeaderTimestamp, "yesterday") },
		"short nonce":     func(h http.Header) { h.Set(sigv1.HeaderNonce, "abc") },
		"bad nonce":       func(h http.Header) { h.Set(sigv1.HeaderNonce, "!!!!!!!!!!!!!!!!!!!!!!!!") },
		"bad signature":   func(h http.Header) { h.Set(sigv1.HeaderSignature, "not base64 !") },
		"short signature": func(h http.Header) { h.Set(sigv1.HeaderSignature, "AAAA") },
	} {
		h := good.Clone()
		mut(h)
		if _, err := sigv1.Parse(h); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestKeyFilesRoundTrip(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	pemBytes, err := sigv1.MarshalPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	back, err := sigv1.ParsePrivateKey(pemBytes)
	if err != nil || !back.Equal(priv) {
		t.Fatalf("%v", err)
	}
	enc := sigv1.EncodePublicKey(pub)
	got, err := sigv1.ParsePublicKey(enc)
	if err != nil || !got.Equal(pub) {
		t.Fatalf("%v", err)
	}
	if _, err := sigv1.ParsePublicKey("AAAA"); err == nil {
		t.Fatal("short public key accepted")
	}
}

func TestQueryStringIsSigned(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	r, _ := http.NewRequest("POST", "https://doot.example.com/invoke?a=1", bytes.NewBufferString("{}"))
	if err := sigv1.Sign(r, "c_0123456789abcdef", priv, now); err != nil {
		t.Fatal(err)
	}
	h, err := sigv1.Parse(r.Header)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Verify(pub, "POST", "doot.example.com", r.URL.RequestURI(), []byte("{}"), now); err != nil {
		t.Fatalf("same query: %v", err)
	}
	for _, p := range []string{"/invoke", "/invoke?a=2", "/invoke?a=1&b=2"} {
		if err := h.Verify(pub, "POST", "doot.example.com", p, []byte("{}"), now); !errors.Is(err, sigv1.ErrBadSignature) {
			t.Errorf("%s: err = %v, want bad signature", p, err)
		}
	}
}
