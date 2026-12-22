package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"doot/internal/agent"
	"doot/internal/capture"
)

const (
	captureAllowlistEnv = "DOOT_CAPTURE_ALLOWLIST"
	// cardModelEnv opts in to model summaries: "anthropic" or "gemini". Unset
	// means every card is structured and nothing leaves the laptop. It is used
	// only for projects whose allowlist entry says `summary: model`.
	cardModelEnv     = "DOOT_CARD_MODEL"
	captureReviewEnv = "DOOT_CAPTURE_REVIEW"
	captureNotesEnv  = "DOOT_CAPTURE_NOTES"
)

// captureCmd runs on the owner's laptop.
//
//	capture list   which sessions would become cards (counts only, no content)
//	capture cards  write a draft card per session into the review folder
func captureCmd(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	if len(args) > 0 && (args[0] == "review" || args[0] == "approve" || args[0] == "reject") {
		return captureReview(args[0], args[1:], getenv, stdout, stderr)
	}
	if len(args) == 0 || (args[0] != "list" && args[0] != "cards") {
		return fmt.Errorf("unknown capture subcommand\n%s", usage)
	}
	sub := args[0]
	fs := newFlags("capture "+sub, stderr)
	allow := fs.String("allowlist", getenv(captureAllowlistEnv), "capture allowlist file (or "+captureAllowlistEnv+")")
	root := fs.String("transcripts", "", "Claude Code transcripts folder (default ~/.claude/projects)")
	since := fs.String("since", "", "only sessions that ended on or after this date (YYYY-MM-DD)")
	var out *string
	if sub == "cards" {
		out = fs.String("out", "", "review folder for draft cards (required; not your notes folder)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *allow == "" {
		return errors.New("--allowlist is required: capture reads only the projects listed there")
	}
	if out != nil && *out == "" {
		return errors.New("--out is required: the review folder where draft cards wait for you")
	}
	projects, err := capture.LoadAllowlist(*allow)
	if err != nil {
		return err
	}
	if *root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		*root = filepath.Join(home, ".claude", "projects")
	}
	o := capture.Options{Root: *root, Projects: projects}
	if *since != "" {
		if o.Since, err = time.Parse("2006-01-02", *since); err != nil {
			return errors.New("--since must be YYYY-MM-DD")
		}
	}
	if sub == "cards" {
		return captureCards(ctx, o, *out, getenv, stdout, stderr)
	}

	inputs, err := capture.Collect(o)
	if err != nil {
		return err
	}
	if len(inputs) == 0 {
		fmt.Fprintln(stdout, "no sessions to capture")
		return nil
	}
	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PROJECT\tSESSION\tENDED\tPROMPTS\tREPLIES\tFILES\tREDACTED")
	for _, in := range inputs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%d\t%d\n", in.Project, in.SessionID, in.End.UTC().Format(time.RFC3339),
			len(in.Prompts), len(in.Replies), len(in.FilesEdited), total(in.Redactions))
	}
	return w.Flush()
}

func total(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

func captureCards(ctx context.Context, o capture.Options, out string, getenv func(string) string, stdout, stderr io.Writer) error {
	// Decide model use before reading anything, so a bad setting fails early.
	var modelProjects []string
	for _, p := range o.Projects {
		if p.Summary == capture.SummaryModel {
			modelProjects = append(modelProjects, p.Name)
		}
	}
	var summarizer capture.Summarizer
	if len(modelProjects) > 0 {
		s, provider, err := cardSummarizer(getenv)
		if err != nil {
			return err
		}
		summarizer = s
		fmt.Fprintf(stderr, "warning: projects %v use model summaries: their redacted prompts and replies are sent to %s.\n", modelProjects, provider)
		if provider == agent.ProviderGemini {
			fmt.Fprintln(stderr, "warning: on Gemini's free tier Google may use what you send and people may review it. Use a paid key.")
		}
	} else if getenv(cardModelEnv) != "" {
		fmt.Fprintf(stderr, "note: %s is set but no project has `summary: model`; all cards are structured.\n", cardModelEnv)
	}

	inputs, err := capture.Collect(o)
	if err != nil {
		return err
	}
	mode := map[string]string{}
	for _, p := range o.Projects {
		mode[p.Name] = p.Summary
	}
	written, existing, failed := 0, 0, 0
	for _, in := range inputs {
		var s capture.Summarizer
		if mode[in.Project] == capture.SummaryModel {
			s = summarizer
		}
		card, err := capture.BuildCard(ctx, in, s)
		if err != nil {
			failed++
			fmt.Fprintf(stderr, "skipped %s/%s: %v\n", in.Project, in.SessionID, err)
			continue
		}
		if s != nil && card.Method != capture.SummaryModel {
			fmt.Fprintf(stderr, "note: model summary failed for %s/%s; wrote a structured card\n", in.Project, in.SessionID)
		}
		path, err := capture.WriteCard(out, card)
		switch {
		case errors.Is(err, capture.ErrCardExists):
			existing++
		case err != nil:
			return err
		default:
			written++
			fmt.Fprintf(stdout, "wrote %s (%s, %d redacted)\n", path, card.Method, total(card.Redactions))
		}
	}
	fmt.Fprintf(stdout, "%d written, %d already there, %d skipped. Cards are drafts: review them before anything is published.\n", written, existing, failed)
	return nil
}

func cardSummarizer(getenv func(string) string) (capture.Summarizer, string, error) {
	provider := getenv(cardModelEnv)
	var key string
	switch provider {
	case agent.ProviderAnthropic:
		key = getenv("ANTHROPIC_API_KEY")
	case agent.ProviderGemini:
		key = getenv("GEMINI_API_KEY")
	case "":
		return nil, "", fmt.Errorf("a project has `summary: model` but %s is not set (anthropic or gemini)", cardModelEnv)
	default:
		return nil, "", fmt.Errorf("%s must be anthropic or gemini", cardModelEnv)
	}
	if key == "" {
		return nil, "", fmt.Errorf("%s=%s needs that provider's API key in the environment", cardModelEnv, provider)
	}
	c, err := agent.NewCompleter(agent.Options{Provider: provider, APIKey: key, MaxTokens: 2048, MaxRetries: 2})
	if err != nil {
		return nil, "", err
	}
	return capture.ModelSummarizer{Complete: c.Complete}, provider, nil
}

// captureReview is the owner's review step (task 17):
//
//	capture review  --review DIR                     list draft cards
//	capture approve --review DIR --notes DIR FILE... publish into the sessions topic folder
//	capture reject  --review DIR FILE...             drop drafts
func captureReview(sub string, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	fs := newFlags("capture "+sub, stderr)
	review := fs.String("review", getenv(captureReviewEnv), "review folder with draft cards (or "+captureReviewEnv+")")
	var notes *string
	if sub == "approve" {
		notes = fs.String("notes", getenv(captureNotesEnv), "the sessions topic folder Doot serves (or "+captureNotesEnv+")")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *review == "" {
		return errors.New("--review is required")
	}
	files := fs.Args()
	if sub == "review" {
		if len(files) != 0 {
			return fmt.Errorf("unexpected argument %q", files[0])
		}
		drafts, err := capture.ListDrafts(*review)
		if err != nil {
			return err
		}
		if len(drafts) == 0 {
			fmt.Fprintln(stdout, "no draft cards")
			return nil
		}
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "FILE\tDATE\tSUMMARY\tTITLE")
		for _, d := range drafts {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", d.File, d.Date, d.Summary, d.Title)
		}
		fmt.Fprintln(w, "\nRead and edit each file, then: doot capture approve --notes <sessions folder> FILE, or doot capture reject FILE.")
		return w.Flush()
	}
	if len(files) == 0 {
		return fmt.Errorf("name at least one card file (see doot capture review)")
	}
	if notes != nil && *notes == "" {
		return errors.New("--notes is required: the folder of your sessions topic in topics.yaml")
	}
	var failed int
	for _, f := range files {
		var err error
		if sub == "approve" {
			var dest string
			if dest, err = capture.Approve(*review, f, *notes, time.Now()); err == nil {
				fmt.Fprintf(stdout, "approved %s -> %s\n", f, dest)
			}
		} else if err = capture.Reject(*review, f); err == nil {
			fmt.Fprintf(stdout, "rejected %s\n", f)
		}
		if err != nil {
			failed++
			fmt.Fprintf(stderr, "%s: %v\n", f, err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d cards not %sd", failed, len(files), sub)
	}
	if sub == "approve" {
		fmt.Fprintln(stdout, "Commit and push your notes repo for the running Doot to serve them.")
	}
	return nil
}

// isLocalCommand: commands that run on the owner's or asker's own machine and
// need none of the service's settings.
func isLocalCommand(args []string) bool {
	return isVersionCommand(args) || isAskCommand(args) || isTeamCommand(args) || (len(args) > 0 && args[0] == "capture")
}

func runLocalCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	if isVersionCommand(args) {
		_, err := fmt.Fprintln(stdout, "doot", version())
		return err
	}
	if args[0] == "capture" {
		return captureCmd(ctx, args[1:], getenv, stdout, stderr)
	}
	if isTeamCommand(args) {
		return runTeamCommand(ctx, args, getenv, stdout, stderr)
	}
	return runAskCommand(ctx, args, getenv, stdout, stderr)
}
