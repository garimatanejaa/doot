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
	"doot/internal/store"
)

const usage = `usage:
  doot                                       run the service
  doot caller add --name NAME --topics a,b   add a caller; prints their token once
  doot caller list                           list callers
  doot caller revoke ID                      revoke a caller
  doot audit export [--format json|csv] [--since DATE] [--request ID]
                                             write the audit trail to stdout
  doot config check [--no-folders]           run the startup checks without starting; prints no secret values
  doot healthcheck                           exit 0 if the running service answers (for container health checks)`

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
	fmt.Fprintln(w, "ID\tNAME\tTOPICS\tSTATUS\tCREATED")
	for _, c := range callers {
		status := "active"
		if c.RevokedAt != nil {
			status = "revoked " + c.RevokedAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.ID, c.Name, strings.Join(c.Topics, ","), status, c.CreatedAt.UTC().Format(time.RFC3339))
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
