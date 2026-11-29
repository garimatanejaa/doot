package a2aserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"doot/internal/store"
)

// maxTokenLen bounds the credential accepted before any lookup. Real tokens
// are about 43 characters.
const maxTokenLen = 256

// CallerLookup finds a caller by the hash of their bearer token. It returns
// store.ErrNotFound when no caller has that hash. store.Store satisfies it.
type CallerLookup interface {
	CallerByTokenHash(ctx context.Context, hash string) (store.Caller, error)
}

type callerKey struct{}

// CallerFromContext returns the authenticated caller for the current request.
func CallerFromContext(ctx context.Context) (store.Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(store.Caller)
	return c, ok
}

// authenticate lets a request through only if it carries a bearer token that
// belongs to a known, unrevoked caller. Everything else gets the same bare 401,
// so a response never says whether a token existed or was revoked. A lookup
// failure denies too (503), never allows.
func authenticate(callers CallerLookup, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			deny(w, "missing_or_malformed")
			return
		}
		caller, err := callers.CallerByTokenHash(r.Context(), store.HashToken(token))
		switch {
		case errors.Is(err, store.ErrNotFound):
			deny(w, "unknown")
			return
		case err != nil:
			slog.Error("caller lookup failed", "err", err)
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		case caller.RevokedAt != nil:
			deny(w, "revoked")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller)))
	})
}

func deny(w http.ResponseWriter, reason string) {
	slog.Warn("auth rejected", "reason", reason) // never log the credential
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// bearerToken extracts the token from "Bearer <token>" (scheme is
// case-insensitive, token is RFC 6750 b64token, bounded in length).
func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || token == "" || len(token) > maxTokenLen {
		return "", false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("-._~+/", c) >= 0:
		case c == '=' && i > 0: // padding, only after the first character
		default:
			return "", false
		}
	}
	return token, true
}

// callerInterceptor copies the authenticated caller into the A2A call context,
// so the executor sees who is asking, and enforces the question length limit and
// the per-caller task cap. It refuses a call with no caller, which keeps the SDK
// handler safe even if the HTTP middleware were bypassed.
type callerInterceptor struct {
	a2asrv.PassthroughCallInterceptor
	room func(callerID string) bool // false: the caller is at their task cap with nothing evictable
}

func (ci callerInterceptor) Before(ctx context.Context, callCtx *a2asrv.CallContext, req *a2asrv.Request) (context.Context, any, error) {
	c, ok := CallerFromContext(ctx)
	if !ok {
		return ctx, nil, a2a.ErrUnauthenticated
	}
	if err := checkQuestion(req.Payload); err != nil {
		return ctx, nil, err
	}
	if send, ok := req.Payload.(*a2a.SendMessageRequest); ok && send.Message != nil && send.Message.TaskID == "" &&
		c.ID != "" && ci.room != nil && !ci.room(c.ID) {
		return ctx, nil, fmt.Errorf("%w: too many open tasks", a2a.ErrServerError)
	}
	callCtx.User = a2asrv.NewAuthenticatedUser(c.ID, map[string]any{"name": c.Name})
	return ctx, nil, nil
}
