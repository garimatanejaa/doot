package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"doot/internal/approval"
	"doot/internal/contacts"
	"doot/internal/pane"
)

// fakeMac stands in for the programs setup talks to.
type fakeMac struct {
	self     string
	have     map[string]bool
	server   string // what `claude mcp get doot` prints, "" for no such server
	claude   [][]string
	cmux     [][]string
	cmuxErr  error
	password string
}

func (f *fakeMac) system() system {
	return system{
		self: func() (string, error) { return f.self, nil },
		look: func(n string) (string, error) {
			if f.have[n] {
				return "/bin/" + n, nil
			}
			return "", errors.New("not found")
		},
		run: func(_ context.Context, _ string, args ...string) (string, error) {
			f.claude = append(f.claude, args)
			if args[1] == "get" {
				if f.server == "" {
					return "No MCP server named \"doot\".", errors.New("exit 1")
				}
				return f.server, nil
			}
			f.server = "doot:\n  Scope: User config (available in all your projects)\n  Type: stdio\n  Command: " + args[6] + "\n  Args: " + args[7] + "\n"
			return "Added", nil
		},
		cmuxRun: func(_ context.Context, _ string, args ...string) error {
			f.cmux = append(f.cmux, args)
			return f.cmuxErr
		},
		password: func(string) (string, error) { return f.password, nil },
	}
}

func envMap(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func setup(t *testing.T, f *fakeMac, env map[string]string, args ...string) (string, error) {
	t.Helper()
	var so, se bytes.Buffer
	err := cmuxCmd(context.Background(), args, envMap(env), f.system(), &so, &se)
	return so.String(), err
}

func TestSetupDoesEverythingOnceAndIsSafeToRepeat(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{contacts.HomeEnv: home, "CMUX_SURFACE_ID": "S-1"}
	f := &fakeMac{self: "/Users/a b/bin/doot", have: map[string]bool{"claude": true, "cmux": true}}

	out, err := setup(t, f, env)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Made your key.", "Added the Doot tools to Claude Code", "Your public key: ", "Opened the Doot pane"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if want := []string{"mcp", "add", "--scope", "user", "doot", "--", "/Users/a b/bin/doot", "ask-mcp"}; !slices.Equal(f.claude[1], want) {
		t.Errorf("claude %q", f.claude[1])
	}
	if want := []string{"new-pane", "--placement", "dock", "--command", "'env' 'DOOT_HOME=" + home + "' '/Users/a b/bin/doot' 'pane'"}; !slices.Equal(f.cmux[0], want) {
		t.Errorf("cmux %q", f.cmux[0])
	}
	key, err := os.ReadFile(contacts.KeyFile(home))
	if err != nil || strings.Contains(out, strings.Split(string(key), "\n")[1]) {
		t.Fatalf("the private key was printed or not made: %v", err)
	}

	// Again, with the pane open: nothing is added, replaced or opened twice.
	f.claude, f.cmux = nil, nil
	if !pane.NewLease(home).Hold() {
		t.Fatal("no lease")
	}
	out, err = setup(t, f, env)
	if err != nil || len(f.claude) != 1 || len(f.cmux) != 0 || strings.Contains(out, "Made your key") || !strings.Contains(out, "already open") {
		t.Fatalf("%v claude %q cmux %q\n%s", err, f.claude, f.cmux, out)
	}
	if again, _ := os.ReadFile(contacts.KeyFile(home)); !bytes.Equal(again, key) {
		t.Fatal("the key was replaced")
	}
}

func TestSetupLeavesOtherThingsAlone(t *testing.T) {
	env := map[string]string{contacts.HomeEnv: t.TempDir()}
	f := &fakeMac{self: "/bin/doot", have: map[string]bool{"claude": true}, server: "doot:\n  Command: /somewhere/else\n  Args: ask-mcp --to https://x\n"}
	out, err := setup(t, f, env)
	if err != nil || len(f.claude) != 1 || !strings.Contains(out, "left alone") || !strings.Contains(out, "not cmux") {
		t.Fatalf("%v %q\n%s", err, f.claude, out)
	}
	// A copy from `go run` is gone a moment later, so nothing may point at it.
	f = &fakeMac{self: "/tmp/go-build123/b001/exe/doot", have: map[string]bool{"claude": true}}
	if _, err := setup(t, f, env); err == nil || len(f.claude) != 0 {
		t.Fatalf("%v %q", err, f.claude)
	}
	// An old cmux is not an error: the rest of the setup stands.
	f = &fakeMac{self: "/bin/doot", have: map[string]bool{"cmux": true}, cmuxErr: errors.New("unknown flag")}
	env["CMUX_WORKSPACE_ID"] = "W"
	if out, err := setup(t, f, env); err != nil || !strings.Contains(out, "0.65") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestSetupNeverKeepsYourPassword(t *testing.T) {
	const password = "owner-token-0123456789abcdefghijklmnopqrstuv"
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+approval.WatchKey(password) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"waiting":[]}`))
	}))
	defer own.Close()
	home := t.TempDir()
	env := map[string]string{contacts.HomeEnv: home}

	f := &fakeMac{self: "/bin/doot", password: "wrong"}
	if _, err := setup(t, f, env, "--owner", own.URL); err == nil {
		t.Fatal("a wrong password was accepted")
	}
	if b, _ := contacts.Load(home); b.Owner != nil {
		t.Fatal("a wrong password was saved")
	}
	f.password = password
	out, err := setup(t, f, env, "--owner", own.URL)
	if err != nil || strings.Contains(out, password) {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := contacts.Load(home)
	if err != nil || b.Owner == nil || b.Owner.WatchKey != approval.WatchKey(password) {
		t.Fatalf("%+v %v", b.Owner, err)
	}
	err = filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if raw, _ := os.ReadFile(p); bytes.Contains(raw, []byte(password)) {
			t.Errorf("%s holds the password", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestColleagueAddRefusesATokenOnTheCommandLine(t *testing.T) {
	env := envMap(map[string]string{contacts.HomeEnv: t.TempDir()})
	run := func(args ...string) (string, error) {
		var so, se bytes.Buffer
		err := runTeamCommand(context.Background(), append([]string{"colleague"}, args...), env, &so, &se)
		return so.String(), err
	}
	if _, err := run("add", "sam", "--url", "https://sam.invalid", "--token-env", "tok_SECRET123"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("%v", err)
	}
	for _, url := range []string{"http://sam.example.com", "https://user:pw@sam.example.com", "sam", ""} {
		if _, err := run("add", "sam", "--url", url, "--caller", "c_1"); err == nil {
			t.Errorf("%q accepted", url)
		}
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "No colleagues yet") {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := run("key"); err != nil || !strings.Contains(out, "caller add") || strings.Contains(out, "PRIVATE") {
		t.Fatalf("%v %s", err, out)
	}
}

// Homebrew keeps each version in its own folder and links the newest one.
func TestSetupPointsAtTheLinkThatSurvivesAnUpdate(t *testing.T) {
	dir := t.TempDir()
	cellar := filepath.Join(dir, "Cellar", "doot", "0.1.0", "bin", "doot")
	link := filepath.Join(dir, "bin", "doot")
	other := filepath.Join(dir, "other")
	for _, d := range []string{filepath.Dir(cellar), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{cellar, other} {
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(cellar, link); err != nil {
		t.Skip("no symlinks here")
	}
	at := func(p string) func(string) (string, error) { return func(string) (string, error) { return p, nil } }
	if got := lasting(cellar, at(link)); got != link {
		t.Errorf("got %s", got)
	}
	if got := lasting(cellar, at(other)); got != cellar {
		t.Errorf("another program called doot was used: %s", got)
	}
	if got := lasting(cellar, func(string) (string, error) { return "", errors.New("none") }); got != cellar {
		t.Errorf("got %s", got)
	}
}
