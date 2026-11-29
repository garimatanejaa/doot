package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func site() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                      {Data: []byte(`<!doctype html><title>Doot</title><script src="/_next/static/chunks/app.js"></script>`)},
		"_next/static/chunks/app.js":      {Data: []byte("console.log('doot')")},
		"_next/static/css/site.css":       {Data: []byte("body{margin:0}")},
		"_next/static/media/font.woff2":   {Data: []byte("wOF2")},
		"secret.txt":                      {Data: []byte("TOP-SECRET-OUTSIDE")},
		"404.html":                        {Data: []byte("not found page")},
		"_next/static/chunks/app.js.map":  {Data: []byte("{}")},
		"_next/static/chunks/nested/a.js": {Data: []byte("a")},
	}
}

func get(h http.Handler, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHomePage(t *testing.T) {
	h := newHandler(site())
	rec := get(h, http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "<title>Doot</title>") {
		t.Fatalf("body = %q", rec.Body.String())
	}
	// The page can change with every release, so browsers must revalidate it.
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("Cache-Control = %q", cc)
	}
}

func TestHeadRequest(t *testing.T) {
	rec := get(newHandler(site()), http.MethodHead, "/")
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD: status %d, %d body bytes", rec.Code, rec.Body.Len())
	}
}

func TestAssets(t *testing.T) {
	h := newHandler(site())
	for path, wantType := range map[string]string{
		"/_next/static/chunks/app.js":    "javascript",
		"/_next/static/css/site.css":     "css",
		"/_next/static/media/font.woff2": "",
	} {
		rec := get(h, http.MethodGet, path)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", path, rec.Code)
			continue
		}
		if wantType != "" && !strings.Contains(rec.Header().Get("Content-Type"), wantType) {
			t.Errorf("%s: content type %q", path, rec.Header().Get("Content-Type"))
		}
		// Next.js puts a content hash in these names, so they never change.
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") || !strings.Contains(cc, "max-age=31536000") {
			t.Errorf("%s: Cache-Control = %q", path, cc)
		}
	}
}

// Only the home page and the build's own assets are served: nothing else in the folder,
// no directories, and no way out of it.
func TestNothingElseIsServed(t *testing.T) {
	h := newHandler(site())
	for _, path := range []string{
		"/secret.txt", "/index.html", "/404.html", "/_next", "/_next/", "/_next/static", "/_next/static/",
		"/_next/static/chunks", "/_next/missing.js", "/_next/static/chunks/nope.js",
		"/../secret.txt", "/_next/../secret.txt", "/_next/static/../../secret.txt",
		"/_next/%2e%2e/secret.txt", "/_next/static/%2e%2e/%2e%2e/secret.txt", "/%2e%2e/secret.txt",
		"/_next/static\\chunks\\app.js", "/_next/static/chunks/app.js%00.png", "//secret.txt",
		"/robots.txt", "/admin", "/.git/config", "/_next/.env",
	} {
		rec := get(h, http.MethodGet, path)
		if rec.Code == http.StatusOK {
			t.Errorf("%q was served (200): %q", path, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "TOP-SECRET-OUTSIDE") {
			t.Errorf("%q leaked a file outside the assets", path)
		}
	}
	// A directory must not produce a listing.
	if body := get(h, http.MethodGet, "/_next/static/chunks/").Body.String(); strings.Contains(body, "app.js") {
		t.Errorf("directory listing: %q", body)
	}
}

func TestOnlyReadMethods(t *testing.T) {
	h := newHandler(site())
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		rec := get(h, m, "/")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s / = %d, want 405", m, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") {
			t.Errorf("%s: Allow = %q", m, allow)
		}
	}
}

// The page is public but must not become a way to attack its visitors or be framed.
func TestSecurityHeaders(t *testing.T) {
	h := newHandler(site())
	for _, path := range []string{"/", "/_next/static/chunks/app.js", "/nope"} {
		rec := get(h, http.MethodGet, path)
		csp := rec.Header().Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'none'", "connect-src 'self'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP lacks %q: %s", path, want, csp)
			}
		}
		if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "http:") || strings.Contains(csp, "*") {
			t.Errorf("%s: CSP is too loose: %s", path, csp)
		}
		for h, want := range map[string]string{
			"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer",
		} {
			if rec.Header().Get(h) != want {
				t.Errorf("%s: %s = %q", path, h, rec.Header().Get(h))
			}
		}
		if rec.Header().Get("Permissions-Policy") == "" {
			t.Errorf("%s: no Permissions-Policy", path)
		}
	}
}

// Before the site has been built there is still a page, so a plain `go run` works.
func TestFallbackPageWhenTheSiteIsNotBuilt(t *testing.T) {
	rec := get(newHandler(fstest.MapFS{".gitkeep": {}}), http.MethodGet, "/")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Doot") {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), ".well-known/agent-card.json") {
		t.Fatal("the fallback page does not point to the agent card")
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("the fallback page has no CSP")
	}
	if get(newHandler(fstest.MapFS{".gitkeep": {}}), http.MethodGet, "/_next/x.js").Code == http.StatusOK {
		t.Fatal("an asset was served from an unbuilt site")
	}
}

var assetRE = regexp.MustCompile(`/_next/[A-Za-z0-9_./~%-]+\.(?:js|css|woff2|woff|json)`)

// Whatever is embedded (the real export, or just the fallback) must be complete: every
// asset the home page points at has to be served.
func TestEmbeddedSiteIsComplete(t *testing.T) {
	h := Handler()
	rec := get(h, http.MethodGet, "/")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Doot") {
		t.Fatalf("home page: status %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	for _, ref := range assetRE.FindAllString(string(body), -1) {
		if r := get(h, http.MethodGet, ref); r.Code != http.StatusOK {
			t.Errorf("the page refers to %s, which is not served (%d)", ref, r.Code)
		}
	}
}

// The page is public and generic: it must not carry anything about an owner or their topics.
func TestEmbeddedSiteHoldsNoOwnerData(t *testing.T) {
	body := get(Handler(), http.MethodGet, "/").Body.String()
	for _, bad := range []string{"DOOT_OWNER", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "token_hash", "sk-ant-"} {
		if strings.Contains(body, bad) {
			t.Errorf("home page contains %q", bad)
		}
	}
}
