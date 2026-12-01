package main

import (
	"errors"
	"fmt"
	"io"

	"doot/internal/config"
)

// configCheck runs the same checks the service runs at startup (environment,
// serve requirements, topics file) and stops there: it opens no database,
// listens on nothing and calls no model. envErr is the error LoadEnv returned,
// if any. --no-folders skips only the check that each topic folder exists, for
// checking a deployment from a machine that does not hold the notes.
//
// Output names settings, never their values, so it is safe in CI logs.
func configCheck(args []string, env config.Env, envErr error, stdout, stderr io.Writer) error {
	fs := newFlags("config check", stderr)
	noFolders := fs.Bool("no-folders", false, "do not require the topic folders to exist on this machine")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("config check takes no arguments")
	}
	if envErr != nil {
		return envErr
	}
	if err := env.RequireServe(); err != nil {
		return err
	}
	load := config.Load
	if *noFolders {
		load = config.Parse
	}
	cfg, err := load(env.TopicsPath)
	if err != nil {
		return err
	}

	counts := map[string]int{}
	for _, t := range cfg.Topics {
		counts[t.Mode]++
	}
	noun := "topics"
	if len(cfg.Topics) == 1 {
		noun = "topic"
	}
	notify := "off"
	if env.NotifyURL != "" {
		notify = "on"
		if env.NotifyContent {
			notify = "on, with question and draft"
		}
	}
	fmt.Fprintf(stdout, "config ok: %d %s (auto %d, ask %d, never %d), provider %s, notifications %s\n",
		len(cfg.Topics), noun, counts[config.ModeAuto], counts[config.ModeAsk], counts[config.ModeNever],
		env.ModelProvider, notify)
	if askWithoutNotifier(cfg.Topics, env.NotifyURL != "") {
		fmt.Fprintln(stdout, "warning: some topics wait for approval but DOOT_NOTIFY_URL is not set")
	}
	if *noFolders {
		fmt.Fprintln(stdout, "note: topic folders were not checked (--no-folders)")
	}
	return nil
}
