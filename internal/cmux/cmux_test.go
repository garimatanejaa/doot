package cmux_test

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"doot/internal/cmux"
)

type recorder struct {
	calls [][]string
	fail  func(args []string) bool
}

func (r *recorder) run(_ context.Context, _ string, args ...string) error {
	r.calls = append(r.calls, args)
	if r.fail != nil && r.fail(args) {
		return errors.New("failed")
	}
	return nil
}

func inside(r *recorder) *cmux.Client {
	env := func(k string) string { return map[string]string{"CMUX_SURFACE_ID": "S-1"}[k] }
	return cmux.Find(env, func(string) (string, error) { return "/bin/cmux", nil }, r.run)
}

func TestOnlyInsideCmux(t *testing.T) {
	have := func(string) (string, error) { return "/bin/cmux", nil }
	none := func(string) (string, error) { return "", exec.ErrNotFound }
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if cmux.Find(env(nil), have, nil) != nil {
		t.Error("another terminal was taken for cmux")
	}
	in := map[string]string{"CMUX_WORKSPACE_ID": "W"}
	if cmux.Find(env(in), have, nil) == nil {
		t.Error("cmux not found")
	}
	if cmux.Find(env(in), none, nil) != nil {
		t.Error("no cmux command, but a client")
	}
	in["CMUX_BUNDLED_CLI_PATH"] = "/Applications/cmux.app/x/cmux"
	if cmux.Find(env(in), none, nil) == nil {
		t.Error("cmux's own copy was not used")
	}
}

// A colleague writes the question that ends up in the alert.
func TestTextInAnAlertCannotBecomeAFlag(t *testing.T) {
	r := &recorder{}
	for _, hostile := range []string{"--clear", "-- --surface x", "--reply", "$(rm -rf ~)"} {
		if err := inside(r).Notify(context.Background(), "S-2", "Sam asks", hostile); err != nil {
			t.Fatal(err)
		}
		got := r.calls[len(r.calls)-1]
		want := []string{"notify", "--title=Sam asks", "--body=" + hostile, "--surface=S-2"}
		if !slices.Equal(got, want) {
			t.Errorf("args = %q", got)
		}
	}
}

func TestAnAlertStillArrivesWhenTheTerminalIsGone(t *testing.T) {
	r := &recorder{fail: func(a []string) bool { return slices.Contains(a, "--surface=S-2") }}
	if err := inside(r).Notify(context.Background(), "S-2", "t", "b"); err != nil || len(r.calls) != 2 {
		t.Fatalf("%v %q", err, r.calls)
	}
}

func TestTellAgentNeedsARealTerminal(t *testing.T) {
	r := &recorder{}
	for _, bad := range []string{"", "--reply-to", "a b", "x;y"} {
		if err := inside(r).TellAgent(context.Background(), bad, "hi"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := inside(r).TellAgent(context.Background(), "S-1", "--hi"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"agent", "message", "S-1", "--from", "Doot", "--", "--hi"}; !slices.Equal(r.calls[0], want) {
		t.Fatalf("args = %q", r.calls[0])
	}
}

func TestOpenDockSurvivesAnyFolderName(t *testing.T) {
	r := &recorder{}
	path := "/Users/a b/it's $HOME/doot"
	if err := inside(r).OpenDock(context.Background(), path, "pane"); err != nil {
		t.Fatal(err)
	}
	line := r.calls[0][len(r.calls[0])-1]
	out, err := exec.Command("sh", "-c", "printf '%s\n' "+line).Output()
	if err != nil || string(out) != path+"\npane\n" {
		t.Fatalf("a shell read %q as %q (%v)", line, out, err)
	}
}

func TestNothingIsEverTyped(t *testing.T) {
	r := &recorder{}
	c, ctx := inside(r), context.Background()
	_ = c.Notify(ctx, "S-1", "t", "b")
	_ = c.TellAgent(ctx, "S-1", "x")
	_ = c.Status(ctx, 2)
	_ = c.Status(ctx, 0)
	_ = c.OpenBrowser(ctx, "http://127.0.0.1:8081/")
	_ = c.OpenDock(ctx, "doot")
	for _, a := range r.calls {
		if strings.HasPrefix(a[0], "send") || a[0] == "paste-buffer" {
			t.Errorf("typed into a terminal: %q", a)
		}
	}
	if err := c.OpenBrowser(ctx, "--profile"); err == nil {
		t.Error("a flag was opened as a page")
	}
}
