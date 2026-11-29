package a2aserver_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"doot/internal/a2aserver"
)

// stubHome answers every request it receives with its own marker.
var stubHome = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	_, _ = io.WriteString(w, "HOME:"+r.URL.Path)
})

func serveWithHome(t *testing.T, home http.Handler) *httptest.Server {
	t.Helper()
	srv, err := startWith(func(u string) a2aserver.Options {
		o := testOptions(u, newFakeCallers())
		o.Home = home
		return o
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func fetch(t *testing.T, method, url string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// The home page is only the page and the build's own files; every other path still 404s.
func TestHomePageIsMountedAtTheRootAndAssets(t *testing.T) {
	srv := serveWithHome(t, stubHome)
	for path, want := range map[string]string{"/": "HOME:/", "/_next/static/chunks/app.js": "HOME:/_next/static/chunks/app.js"} {
		if code, body := fetch(t, "GET", srv.URL+path); code != http.StatusOK || body != want {
			t.Errorf("GET %s = %d %q, want 200 %q", path, code, body, want)
		}
	}
	for _, path := range []string{"/metrics", "/admin", "/topics.yaml", "/notes", "/index.html", "/invoke/x", "/_nextfoo"} {
		if code, body := fetch(t, "GET", srv.URL+path); code != http.StatusNotFound {
			t.Errorf("GET %s = %d %q, want 404", path, code, body)
		}
	}
}

// Without a home page configured, the root is 404 as before.
func TestNoHomePageByDefault(t *testing.T) {
	srv := serveWithHome(t, nil)
	for _, path := range []string{"/", "/_next/static/a.js"} {
		if code, _ := fetch(t, "GET", srv.URL+path); code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, code)
		}
	}
}

// Adding a public page must not loosen anything about the agent endpoint or the card.
func TestHomePageDoesNotChangeTheAgentEndpoint(t *testing.T) {
	srv := serveWithHome(t, stubHome)

	if code, _ := fetch(t, "POST", srv.URL+"/invoke"); code != http.StatusUnauthorized {
		t.Errorf("POST /invoke without a token = %d, want 401", code)
	}
	if code, _ := fetch(t, "GET", srv.URL+"/invoke"); code == http.StatusOK {
		t.Error("GET /invoke answered 200")
	}
	code, body := fetch(t, "GET", srv.URL+"/.well-known/agent-card.json")
	if code != http.StatusOK || !strings.Contains(body, `"skills":[]`) {
		t.Errorf("agent card = %d %q", code, body)
	}
	// The page cannot be used to write anything.
	if code, _ := fetch(t, "POST", srv.URL+"/"); code == http.StatusOK {
		t.Error("POST / answered 200")
	}
}
