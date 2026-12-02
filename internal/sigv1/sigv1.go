// Package sigv1 signs and verifies Doot requests with Ed25519 (task 19), as an
// option beside bearer tokens. The signer adds four headers:
//
//	Doot-Caller:    the caller id the owner gave out (c_ + 16 hex)
//	Doot-Timestamp: Unix seconds
//	Doot-Nonce:     16 random bytes, base64url, never reused
//	Doot-Signature: base64 Ed25519 signature of Message(...)
//
// The signed message binds the method, host, path, timestamp, nonce and the
// SHA-256 of the body, so a signature cannot be moved to another request or
// server. The verifier rejects a timestamp more than MaxSkew from its clock;
// the server also records each nonce until it expires, so a replay fails.
package sigv1

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Header names.
const (
	HeaderCaller    = "Doot-Caller"
	HeaderTimestamp = "Doot-Timestamp"
	HeaderNonce     = "Doot-Nonce"
	HeaderSignature = "Doot-Signature"
)

// MaxSkew is how far a request's timestamp may be from the server's clock.
const MaxSkew = 5 * time.Minute

// Errors. They never carry header values.
var (
	ErrMalformed    = errors.New("sigv1: malformed signature headers")
	ErrStale        = errors.New("sigv1: timestamp outside the allowed window")
	ErrBadSignature = errors.New("sigv1: bad signature")
)

var (
	callerRE = regexp.MustCompile(`^c_[0-9a-f]{16}$`)
	nonceRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{22,64}$`)
)

// Present reports whether h carries any signature header.
func Present(h http.Header) bool {
	return h.Get(HeaderSignature) != "" || h.Get(HeaderCaller) != ""
}

// Message is the exact byte string that is signed. path is the request target
// as sent: the escaped path plus "?" and the raw query when there is one
// (url.URL.RequestURI), so a changed query breaks the signature.
func Message(method, host, path string, timestamp int64, nonce string, body []byte) []byte {
	sum := sha256.Sum256(body)
	var b bytes.Buffer
	b.WriteString("doot-sig-v1\n")
	b.WriteString(strings.ToUpper(method) + "\n")
	b.WriteString(strings.ToLower(host) + "\n")
	b.WriteString(path + "\n")
	b.WriteString(strconv.FormatInt(timestamp, 10) + "\n")
	b.WriteString(nonce + "\n")
	b.WriteString(hex.EncodeToString(sum[:]))
	return b.Bytes()
}

// Sign adds the signature headers to r for callerID, reading and restoring
// its body.
func Sign(r *http.Request, callerID string, priv ed25519.PrivateKey, now time.Time) error {
	if !callerRE.MatchString(callerID) {
		return errors.New("sigv1: invalid caller id")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return errors.New("sigv1: invalid private key")
	}
	var body []byte
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return err
		}
		body = b
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
		r.ContentLength = int64(len(body))
	}
	nb := make([]byte, 16)
	if _, err := rand.Read(nb); err != nil {
		return err
	}
	nonce := base64.RawURLEncoding.EncodeToString(nb)
	ts := now.Unix()
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	sig := ed25519.Sign(priv, Message(r.Method, host, r.URL.RequestURI(), ts, nonce, body))
	r.Header.Set(HeaderCaller, callerID)
	r.Header.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	r.Header.Set(HeaderNonce, nonce)
	r.Header.Set(HeaderSignature, base64.StdEncoding.EncodeToString(sig))
	return nil
}

// Headers are the parsed signature headers of one request.
type Headers struct {
	CallerID  string
	Timestamp int64
	Nonce     string
	signature []byte
}

// Parse reads and checks the format of the signature headers.
func Parse(h http.Header) (Headers, error) {
	out := Headers{CallerID: h.Get(HeaderCaller), Nonce: h.Get(HeaderNonce)}
	if !callerRE.MatchString(out.CallerID) || !nonceRE.MatchString(out.Nonce) {
		return Headers{}, ErrMalformed
	}
	ts, err := strconv.ParseInt(h.Get(HeaderTimestamp), 10, 64)
	if err != nil || ts <= 0 {
		return Headers{}, ErrMalformed
	}
	out.Timestamp = ts
	sig, err := base64.StdEncoding.DecodeString(h.Get(HeaderSignature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Headers{}, ErrMalformed
	}
	out.signature = sig
	return out, nil
}

// Verify checks the timestamp window, then the signature over the request.
func (h Headers) Verify(pub ed25519.PublicKey, method, host, path string, body []byte, now time.Time) error {
	at := time.Unix(h.Timestamp, 0)
	if d := now.Sub(at); d > MaxSkew || d < -MaxSkew {
		return ErrStale
	}
	if len(pub) != ed25519.PublicKeySize {
		return ErrBadSignature
	}
	if !ed25519.Verify(pub, Message(method, host, path, h.Timestamp, h.Nonce, body), h.signature) {
		return ErrBadSignature
	}
	return nil
}

// Key file helpers. The private key is PKCS#8 PEM; the public key is the raw
// 32 bytes in standard base64, short enough to paste.

const pemType = "PRIVATE KEY"

// MarshalPrivateKey returns priv as PKCS#8 PEM.
func MarshalPrivateKey(priv ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der}), nil
}

// ParsePrivateKey reads a PKCS#8 PEM Ed25519 private key.
func ParsePrivateKey(data []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != pemType {
		return nil, errors.New("sigv1: not a PEM private key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("sigv1: unreadable private key")
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("sigv1: not an Ed25519 key")
	}
	return priv, nil
}

// EncodePublicKey returns pub in standard base64.
func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

// ParsePublicKey reads a base64 Ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("sigv1: a public key is 32 bytes in base64")
	}
	return ed25519.PublicKey(b), nil
}
