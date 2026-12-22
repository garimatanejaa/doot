package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"doot/internal/config"
	"doot/internal/sigv1"
	"doot/internal/store"
)

const usage = `usage:
  doot                                       run the service
  doot version                               print the version
  doot caller add --name NAME --topics a,b [--public-key KEY]
                                             add a caller; prints their token once (or registers their key)
  doot caller list                           list callers
  doot caller revoke ID                      revoke a caller
  doot audit export [--format json|csv] [--since DATE] [--request ID]
                                             write the audit trail to stdout
  doot config check [--no-folders]           run the startup checks without starting; prints no secret values
  doot healthcheck                           exit 0 if the running service answers (for container health checks)
  doot ask --to URL --topic TOPIC "question" [--wait 2m]
                                             ask a colleague's Doot (token in DOOT_ASK_TOKEN); waits for review
  doot ask --to URL --check TASK_ID          check a question that was still waiting
  doot keygen --out FILE                     make a key pair for signed requests (DOOT_ASK_KEY_FILE, DOOT_ASK_CALLER)
  doot cmux [--owner URL]                    set up asking from cmux and Claude Code, and open the Doot pane
  doot pane                                  show the Doot pane in this terminal
  doot colleague key|add|list|remove         your address book of colleagues to ask
  doot ask-mcp [--to URL [--name NAME]]      serve the asking tools over stdio, for your address book or one colleague
  doot capture list --allowlist FILE [--transcripts DIR] [--since DATE]
                                             list sessions of allowlisted projects that would become cards (counts only)
  doot capture cards --allowlist FILE --out DIR [--transcripts DIR] [--since DATE]
                                             write a draft card per session into the review folder DIR
  doot capture review --review DIR           list draft cards waiting for review
  doot capture approve --review DIR --notes SESSIONS_DIR FILE...
                                             publish approved cards into the sessions topic folder
  doot capture reject --review DIR FILE...   drop draft cards (they are not captured again)`

// runCLI runs one management command. Nothing here ever logs a token; the
// only place a token is written is the add command's stdout, once.
func runCLI(ctx context.Context, args []string, env config.Env, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "healthcheck" {
		return healthcheck(ctx, args[1:], env, stdout, stderr)
	}
	if len(args) > 0 && args[0] == "audit" {
		if len(args) < 2 || args[1] != "export" {
			return fmt.Errorf("unknown audit subcommand\n%s", usage)
		}
		return auditExport(ctx, args[2:], env, stdout, stderr)
	}
	if len(args) == 0 || args[0] != "caller" {
		return fmt.Errorf("unknown command\n%s", usage)
	}
	if len(args) < 2 {
		return fmt.Errorf("missing caller subcommand\n%s", usage)
	}
	switch args[1] {
	case "add":
		return callerAdd(ctx, args[2:], env, stdout, stderr)
	case "list":
		return callerList(ctx, args[2:], env, stdout, stderr)
	case "revoke":
		return callerRevoke(ctx, args[2:], env, stdout, stderr)
	}
	return fmt.Errorf("unknown caller subcommand %q\n%s", args[1], usage)
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func callerAdd(ctx context.Context, args []string, env config.Env, stdout, stderr io.Writer) error {
	fs := newFlags("caller add", stderr)
	name := fs.String("name", "", "caller's name")
	topicsFlag := fs.String("topics", "", "comma-separated topics the caller may ask about")
	pubKey := fs.String("public-key", "", "register the caller's Ed25519 public key (from doot keygen) instead of issuing a token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if strings.TrimSpace(*name) == "" {
		return errors.New("--name is required")
	}
	if *topicsFlag == "" {
		return errors.New("--topics is required")
	}
	topics := strings.Split(*topicsFlag, ",")
	for _, t := range topics {
		if !config.ValidTopicName(t) {
			return fmt.Errorf("invalid topic name %q (lowercase letters, digits, - and _)", t)
		}
	}

	s, err := store.Open(ctx, env.DBPath)
	if err != nil {
		return err
	}
	defer s.Close()

	if *pubKey != "" {
		pub, err := sigv1.ParsePublicKey(*pubKey)
		if err != nil {
			return err
		}
		c, err := s.AddKeyCaller(ctx, *name, topics, sigv1.EncodePublicKey(pub))
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "caller added: %s (%s)\n", c.ID, c.Name)
		fmt.Fprintf(stdout, "topics: %s\n", strings.Join(c.Topics, ","))
		fmt.Fprintln(stdout, "auth: signed requests with their key; no token was issued.")
		address := "<your Doot's address>"
		if strings.HasPrefix(env.PublicURL, "https://") {
			address = env.PublicURL
		}
		fmt.Fprintf(stdout, "Give them the caller id %s. They run:\n  doot colleague add <a short name for you> --url %s --caller %s\n", c.ID, address, c.ID)
		return nil
	}
	token, err := store.NewToken()
	if err != nil {
		return err
	}
	c, err := s.AddCaller(ctx, *name, topics, store.HashToken(token))
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "caller added: %s (%s)\n", c.ID, c.Name)
	fmt.Fprintf(stdout, "topics: %s\n", strings.Join(c.Topics, ","))
	fmt.Fprintf(stdout, "token: %s\n", token)
	fmt.Fprintln(stdout, "Save this token now. It is shown only once and is not stored.")
	return nil
}

func callerList(ctx context.Context, args []string, env config.Env, stdout, stderr io.Writer) error {
	fs := newFlags("caller list", stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	s, err := store.Open(ctx, env.DBPath)
	if err != nil {
		return err
	}
	defer s.Close()
	callers, err := s.ListCallers(ctx)
	if err != nil {
		return err
	}
	if len(callers) == 0 {
		fmt.Fprintln(stdout, "no callers")
		return nil
	}
	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tTOPICS\tAUTH\tSTATUS\tCREATED")
	for _, c := range callers {
		status := "active"
		if c.RevokedAt != nil {
			status = "revoked " + c.RevokedAt.UTC().Format(time.RFC3339)
		}
		auth := "token"
		if c.PublicKey != "" {
			auth = "key"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", c.ID, c.Name, strings.Join(c.Topics, ","), auth, status, c.CreatedAt.UTC().Format(time.RFC3339))
	}
	return w.Flush()
}

func callerRevoke(ctx context.Context, args []string, env config.Env, stdout, stderr io.Writer) error {
	fs := newFlags("caller revoke", stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("revoke takes exactly one caller id")
	}
	id := fs.Arg(0)
	s, err := store.Open(ctx, env.DBPath)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.RevokeCaller(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errors.New("no caller found") // do not echo the argument
		}
		return err
	}
	fmt.Fprintf(stdout, "revoked %s\n", id)
	return nil
}
