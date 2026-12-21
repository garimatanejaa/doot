// Package cmux drives the cmux terminal (https://cmux.com) through its command
// line: alerts, the sidebar pill, the Dock and the browser beside the terminal.
// It never types into a terminal: `cmux send` is not used here, on purpose.
//
// Commands checked against cmux 0.65 (docs/cli-contract.md in its repository).
package cmux

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const timeout = 10 * time.Second

// SurfaceEnv is the terminal a program runs in, set by cmux.
const SurfaceEnv = "CMUX_SURFACE_ID"

// Run runs one command without a shell.
type Run func(ctx context.Context, name string, args ...string) error

// Client talks to the running cmux app. The zero value is not usable; see Find.
type Client struct {
	bin string
	run Run
}

// Find returns a client if this program runs inside cmux, or nil.
func Find(getenv func(string) string, look func(string) (string, error), run Run) *Client {
	if getenv(SurfaceEnv) == "" && getenv("CMUX_WORKSPACE_ID") == "" {
		return nil
	}
	if bin, err := look("cmux"); err == nil {
		return &Client{bin: bin, run: run}
	}
	// cmux names its own copy when it is not on the PATH.
	if bin := getenv("CMUX_BUNDLED_CLI_PATH"); filepath.IsAbs(bin) {
		return &Client{bin: bin, run: run}
	}
	return nil
}

// Exec is the real Run.
func Exec(ctx context.Context, name string, args ...string) error {
	return exec.CommandContext(ctx, name, args...).Run()
}

func (c *Client) do(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.run(ctx, c.bin, args...)
}

var surfaceRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:-]{0,63}$`)

// Surface returns id if it is a plausible terminal id, else "".
func Surface(id string) string {
	if surfaceRE.MatchString(id) {
		return id
	}
	return ""
}

// Notify alerts you. With a surface the alert lights up that terminal, and if
// it is gone the alert goes to the current one. The text is passed as
// --flag=value, so words in it can never be read as another flag.
func (c *Client) Notify(ctx context.Context, surface, title, body string) error {
	args := []string{"notify", "--title=" + title, "--body=" + body}
	if surface = Surface(surface); surface != "" {
		if c.do(ctx, append(args, "--surface="+surface)...) == nil {
			return nil
		}
	}
	return c.do(ctx, args...)
}

// TellAgent leaves a message for the agent in a terminal. cmux hands it over
// through the agent's own hooks and never types it. Only pass words written by
// Doot: an agent may act on them.
func (c *Client) TellAgent(ctx context.Context, surface, text string) error {
	if surface = Surface(surface); surface == "" {
		return errors.New("cmux: no terminal to tell")
	}
	return c.do(ctx, "agent", "message", surface, "--from", "Doot", "--", text)
}

// Status shows how many things wait for you in the sidebar, and nothing for 0.
func (c *Client) Status(ctx context.Context, n int) error {
	if n == 0 {
		return c.do(ctx, "clear-status", "doot")
	}
	return c.do(ctx, "set-status", "doot", strconv.Itoa(n)+" waiting", "--icon", "bubble.left.fill", "--color", "#ff9500")
}

// OpenBrowser opens a page beside the terminal.
func (c *Client) OpenBrowser(ctx context.Context, url string) error {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return errors.New("cmux: not a web address")
	}
	return c.do(ctx, "browser", "open", url, "--focus", "true")
}

// OpenDock starts argv in a new terminal in the Dock and shows the Dock.
func (c *Client) OpenDock(ctx context.Context, argv ...string) error {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = quote(a)
	}
	if err := c.do(ctx, "new-pane", "--placement", "dock", "--command", strings.Join(quoted, " ")); err != nil {
		return err
	}
	return c.do(ctx, "right-sidebar", "set", "dock", "--no-focus")
}

// quote makes one word for a shell: cmux types the command into one.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
