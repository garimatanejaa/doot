package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"doot/internal/asker"
)

// The asking side reads its token from the environment, never from a flag,
// so it does not show up in the process list or shell history.
const (
	askTokenEnv   = "DOOT_ASK_TOKEN"
	askURLEnv     = "DOOT_ASK_URL"
	askKeyFileEnv = "DOOT_ASK_KEY_FILE" // signed requests (task 19): the private key file from doot keygen
	askCallerEnv  = "DOOT_ASK_CALLER"   // ...and the caller id the colleague gave you
)

// askOptions builds the client options from the environment: a token, or a
// key file plus caller id for signed requests.
func askOptions(to string, poll time.Duration, getenv func(string) string) (asker.Options, error) {
	o := asker.Options{BaseURL: to, Token: getenv(askTokenEnv), PollEvery: poll}
	keyFile, caller := getenv(askKeyFileEnv), getenv(askCallerEnv)
	if keyFile == "" && caller == "" {
		return o, nil
	}
	if keyFile == "" || caller == "" {
		return o, fmt.Errorf("signed requests need both %s and %s", askKeyFileEnv, askCallerEnv)
	}
	if o.Token != "" {
		return o, fmt.Errorf("set %s or a signing key, not both", askTokenEnv)
	}
	key, err := loadPrivateKey(keyFile)
	if err != nil {
		return o, err
	}
	o.CallerID, o.PrivateKey = caller, key
	return o, nil
}

// errNotAnswered makes `doot ask` exit non-zero when no answer came back
// (still waiting, declined or failed); the reason is already on stdout.
var errNotAnswered = errors.New("no answer yet")

// isAskCommand reports whether args name an asking command. They run on the
// asker's machine and need none of the service's environment.
func isAskCommand(args []string) bool {
	return len(args) > 0 && (args[0] == "ask" || args[0] == "ask-mcp" || args[0] == "keygen")
}

func runAskCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	if args[0] == "keygen" {
		return keygen(args[1:], stdout, stderr)
	}
	if args[0] == "ask-mcp" {
		return askMCP(ctx, args[1:], getenv, stderr)
	}
	return askCmd(ctx, args[1:], getenv, stdout, stderr)
}

func askCmd(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	fs := newFlags("ask", stderr)
	to := fs.String("to", getenv(askURLEnv), "the colleague's Doot URL (or "+askURLEnv+")")
	topic := fs.String("topic", "", "the topic to ask about")
	check := fs.String("check", "", "check a waiting task by id instead of asking a new question")
	wait := fs.Duration("wait", 2*time.Minute, "how long to wait for an answer the owner must review (0: do not wait)")
	poll := fs.Duration("poll", asker.DefaultPollEvery, "how often to check while waiting")
	if err := fs.Parse(args); err != nil {
		return err
	}
	question := strings.TrimSpace(strings.Join(fs.Args(), " "))
	switch {
	case *check == "" && (*topic == "" || question == ""):
		return errors.New(`usage: doot ask --to URL --topic TOPIC "question"   (token in ` + askTokenEnv + `)`)
	case *check != "" && (*topic != "" || question != ""):
		return errors.New("--check takes no topic or question")
	case *wait < 0 || *poll <= 0:
		return errors.New("--wait must be 0 or more and --poll more than 0")
	}

	o, err := askOptions(*to, *poll, getenv)
	if err != nil {
		return err
	}
	c, err := asker.New(ctx, o)
	if err != nil {
		return err
	}
	var r asker.Result
	if *check != "" {
		r, err = c.Check(ctx, *check)
	} else {
		r, err = c.Ask(ctx, *topic, question)
	}
	if err != nil {
		return err
	}
	if r.State == asker.Waiting && *wait > 0 {
		fmt.Fprintf(stderr, "waiting up to %s for the owner's review...\n", *wait)
		if r, err = c.Wait(ctx, r, *wait); err != nil {
			return err
		}
	}
	fmt.Fprint(stdout, r.Text())
	switch r.State {
	case asker.Completed:
		return nil
	case asker.Waiting:
		fmt.Fprintf(stdout, "Check again with: doot ask --to %s --check %s\n", *to, r.TaskID)
	}
	return errNotAnswered
}

// askMCP serves the asking tools over stdio for an agent such as Claude Code:
// for one colleague with --to, or for everyone in the address book without it.
func askMCP(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer) error {
	fs := newFlags("ask-mcp", stderr)
	to := fs.String("to", getenv(askURLEnv), "the colleague's Doot URL (or "+askURLEnv+")")
	name := fs.String("name", "the colleague", "the colleague's name, used in the tool descriptions")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *to == "" {
		return serveTeam(ctx, getenv)
	}
	o, err := askOptions(*to, 0, getenv)
	if err != nil {
		return err
	}
	c, err := asker.New(ctx, o)
	if err != nil {
		return err
	}
	return asker.NewMCPServer(c, *name).Run(ctx, &mcp.StdioTransport{})
}
