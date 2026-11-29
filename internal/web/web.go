// Package web serves Doot's public home page: a static Next.js export (built from
// ../../web) embedded in the binary. It serves exactly two things, the page at "/" and
// the build's own files under "/_next/", and nothing else. It needs no Node at runtime.
//
// The page is generic on purpose: no owner name, no topics, no settings. It works out
// its own address in the browser and checks the public agent card.
package web

import (
	"embed"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// dist is the built site. The folder always holds a .gitkeep; the real export is put
// here by `npm run build:embed` (see web/README.md) and by the Docker builds. "all:" is
// needed because the export's folder is named "_next", which embed skips by default.
//
//go:embed all:dist
var dist embed.FS

// Handler serves the embedded site. Mount it at "GET /{$}" and "GET /_next/{path...}".
func Handler() http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		sub = dist // cannot happen: the folder is embedded above
	}
	return newHandler(sub)
}

const csp = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self'; connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func setSecurityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
}

func newHandler(site fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w.Header())
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		p := r.URL.Path
		switch {
		case p == "/":
			serveFile(w, r, site, "index.html", "no-cache", fallbackPage)
		case strings.HasPrefix(p, "/_next/"):
			name := strings.TrimPrefix(p, "/")
			// fs.ValidPath refuses "..", empty elements, a leading or trailing slash, and "\\" is
			// not a separator here, so a name that passes can only name a file inside the site.
			if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") || path.Clean(name) != name {
				http.NotFound(w, r)
				return
			}
			serveFile(w, r, site, name, "public, max-age=31536000, immutable", "")
		default:
			http.NotFound(w, r)
		}
	})
}

// serveFile serves one regular file. A missing file is a 404, except for the page itself,
// which falls back to a built-in page so an unbuilt checkout still works. Directories are
// never listed.
func serveFile(w http.ResponseWriter, r *http.Request, site fs.FS, name, cacheControl, fallback string) {
	f, err := site.Open(name)
	if err == nil {
		defer f.Close()
		info, statErr := f.Stat()
		rs, seekable := f.(io.ReadSeeker)
		if statErr == nil && info.Mode().IsRegular() && seekable {
			w.Header().Set("Cache-Control", cacheControl)
			http.ServeContent(w, r, name, time.Time{}, rs)
			return
		}
	}
	if fallback != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", cacheControl)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, fallback)
		}
		return
	}
	http.NotFound(w, r)
}

// fallbackPage is shown only when the Next.js site has not been built into the binary.
const fallbackPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Doot</title>
<style>body{font:16px/1.6 system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem}code{background:#eee;padding:.1rem .3rem;border-radius:3px}</style>
</head><body>
<h1>Doot</h1>
<p>This is a Doot agent: it answers questions from its owner's shared notes over the A2A protocol, and the owner decides what is shared.</p>
<p>The agent card is at <a href="/.well-known/agent-card.json"><code>/.well-known/agent-card.json</code></a>. Access needs a token from the owner.</p>
</body></html>
`
