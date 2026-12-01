package approval

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"doot/internal/store"
)

// minTokenLen is the shortest owner token accepted.
const minTokenLen = 32

// maxFormBytes bounds a decision form; the text limit is far below it.
const maxFormBytes = 64 << 10

const recentShown = 20

// Callers looks callers up by id, to show who asked. *store.SQLite satisfies it.
type Callers interface {
	CallerByID(ctx context.Context, id string) (store.Caller, error)
}

type page struct {
	q         *Queue
	callers   Callers
	tokenHash [sha256.Size]byte
	csrfKey   []byte
}

// NewHandler returns the owner's page: list, detail, approve (optionally
// edited) and reject. Every route, including unknown paths, requires HTTP
// Basic auth with user "owner" and ownerToken as the password. Decisions also
// need a per-request CSRF token. Questions and drafts are untrusted text and
// are always HTML-escaped. Serve it only on its own listener, never the public one.
func NewHandler(q *Queue, callers Callers, ownerToken string) (http.Handler, error) {
	if len(ownerToken) < minTokenLen {
		return nil, errors.New("approval: owner token is too short")
	}
	if q == nil || callers == nil {
		return nil, errors.New("approval: a queue and a caller lookup are required")
	}
	p := &page{q: q, callers: callers, tokenHash: sha256.Sum256([]byte(ownerToken))}
	key := sha256.Sum256([]byte("doot-csrf:" + ownerToken))
	p.csrfKey = key[:]

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", p.list)
	mux.HandleFunc("GET /request/{id}", p.detail)
	mux.HandleFunc("POST /request/{id}/approve", p.approve)
	mux.HandleFunc("POST /request/{id}/reject", p.reject)
	return p.guard(mux), nil
}

// guard authenticates first, so unauthenticated callers learn nothing, not
// even which paths exist, then sets strict response headers.
func (p *page) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		gotUser := sha256.Sum256([]byte(user))
		wantUser := sha256.Sum256([]byte("owner"))
		gotPass := sha256.Sum256([]byte(pass))
		userOK := subtle.ConstantTimeCompare(gotUser[:], wantUser[:])
		passOK := subtle.ConstantTimeCompare(gotPass[:], p.tokenHash[:])
		if !ok || userOK&passOK != 1 {
			slog.Warn("owner page auth rejected") // never log the credentials
			w.Header().Set("WWW-Authenticate", `Basic realm="Doot owner", charset="UTF-8"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (p *page) csrf(id string) string {
	m := hmac.New(sha256.New, p.csrfKey)
	m.Write([]byte("decide:" + id))
	return hex.EncodeToString(m.Sum(nil))
}

func (p *page) csrfOK(id, got string) bool {
	return hmac.Equal([]byte(p.csrf(id)), []byte(got))
}

// view is an Item prepared for display.
type view struct {
	Item
	AskerName string
	Grounded  bool
	CSRF      string
}

func (p *page) view(ctx context.Context, it Item) view {
	name := it.CallerID
	if c, err := p.callers.CallerByID(ctx, it.CallerID); err == nil && c.Name != "" {
		name = c.Name
	}
	return view{Item: it, AskerName: name, Grounded: len(it.DraftSources) > 0, CSRF: p.csrf(it.ID)}
}

func (p *page) render(w http.ResponseWriter, t *template.Template, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.Execute(w, data); err != nil {
		slog.Error("owner page render failed", "err", err)
	}
}

func (p *page) list(w http.ResponseWriter, r *http.Request) {
	var data struct{ Pending, Recent []view }
	for _, it := range p.q.Pending(r.Context()) {
		data.Pending = append(data.Pending, p.view(r.Context(), it))
	}
	for _, it := range p.q.Recent(r.Context(), recentShown) {
		data.Recent = append(data.Recent, p.view(r.Context(), it))
	}
	p.render(w, listTmpl, data)
}

func (p *page) detail(w http.ResponseWriter, r *http.Request) {
	it, err := p.q.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p.render(w, detailTmpl, p.view(r.Context(), it))
}

// form reads a decision form, bounded in size, and checks the CSRF token.
func (p *page) form(w http.ResponseWriter, r *http.Request, id string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "bad request", http.StatusBadRequest)
		}
		return false
	}
	if !p.csrfOK(id, r.PostForm.Get("csrf")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func (p *page) approve(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !p.form(w, r, id) {
		return
	}
	text := r.PostForm.Get("text")
	if !utf8.ValidString(text) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p.done(w, r, p.q.Approve(r.Context(), id, text))
}

func (p *page) reject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !p.form(w, r, id) {
		return
	}
	p.done(w, r, p.q.Reject(r.Context(), id))
}

func (p *page) done(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		http.Redirect(w, r, "/", http.StatusSeeOther)
	case errors.Is(err, ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, ErrAlreadyDecided):
		http.Error(w, "already decided", http.StatusConflict)
	case errors.Is(err, ErrAudit):
		http.Error(w, "could not record the decision; nothing was changed", http.StatusInternalServerError)
	default:
		http.Error(w, "bad request", http.StatusBadRequest)
	}
}

const style = `<style>body{font:16px/1.5 system-ui,sans-serif;max-width:46rem;margin:2rem auto;padding:0 1rem}
pre,textarea{font:inherit;white-space:pre-wrap;width:100%;box-sizing:border-box}
textarea{min-height:12rem}.warn{background:#fff3cd;padding:.5rem 1rem;border-radius:4px}
.meta{color:#555}button{font:inherit;padding:.4rem 1rem;margin:.3rem .3rem .3rem 0}table{border-collapse:collapse}td,th{padding:.3rem .8rem;text-align:left}</style>`

var listTmpl = template.Must(template.New("list").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8">
<title>Doot: approvals</title>` + style + `</head><body><h1>Waiting for you</h1>
{{if .Pending}}<table><tr><th>Asked</th><th>From</th><th>Topic</th><th>Question</th></tr>
{{range .Pending}}<tr><td>{{.CreatedAt.Format "2006-01-02 15:04"}}</td><td>{{.AskerName}}</td><td>{{.Topic}}</td>
<td><a href="/request/{{.ID}}">{{.Question}}</a></td></tr>{{end}}</table>
{{else}}<p>Nothing waiting.</p>{{end}}
{{if .Recent}}<h2>Recently decided</h2><table><tr><th>Decided</th><th>From</th><th>Question</th><th>Result</th></tr>
{{range .Recent}}<tr><td>{{.DecidedAt.Format "2006-01-02 15:04"}}</td><td>{{.AskerName}}</td>
<td><a href="/request/{{.ID}}">{{.Question}}</a></td><td>{{.State}}</td></tr>{{end}}</table>{{end}}
</body></html>`))

var detailTmpl = template.Must(template.New("detail").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8">
<title>Doot: review</title>` + style + `</head><body><p><a href="/">&larr; All requests</a></p>
<h1>Review a drafted answer</h1>
<p class="meta">From <strong>{{.AskerName}}</strong> on topic <strong>{{.Topic}}</strong>, asked {{.CreatedAt.Format "2006-01-02 15:04"}} UTC. State: {{.State}}.</p>
<h2>Their question</h2><pre>{{.Question}}</pre>
<h2>Draft</h2>
{{if .Grounded}}<p class="meta">Notes used:</p><ul>{{range .DraftSources}}<li>{{.Path}} (updated {{.UpdatedAt.Format "2006-01-02"}}){{if .SupersededBy}}, superseded by {{.SupersededBy}}{{else if .Superseded}}, marked superseded{{end}}{{if not .ReviewBy.IsZero}}, review by {{.ReviewBy.Format "2006-01-02"}}{{end}}</li>{{end}}</ul>
{{else}}<p class="warn">This draft is not based on any note. Check it carefully before approving.</p>{{end}}
{{if eq .State.String "pending"}}
<form method="post" action="/request/{{.ID}}/approve">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<p><label for="text">Answer to send (edit if needed):</label></p>
<textarea id="text" name="text">{{.DraftText}}</textarea>
<p class="meta">Approving sends this text to the asker, labeled as reviewed and approved by you. Dates, budgets and approvals in it become your word.</p>
<button type="submit">Approve and send</button></form>
<form method="post" action="/request/{{.ID}}/reject"><input type="hidden" name="csrf" value="{{.CSRF}}">
<button type="submit">Reject</button></form>
{{else}}<pre>{{.DraftText}}</pre>
{{if .FinalText}}<h2>Sent</h2><pre>{{.FinalText}}</pre>{{end}}
<p>This request was {{.State}}{{if .Verdict}} ({{.Verdict}}){{end}}.</p>{{end}}
</body></html>`))
