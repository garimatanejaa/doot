package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"doot/internal/a2aserver"
	"doot/internal/agent"
	"doot/internal/approval"
	"doot/internal/config"
	"doot/internal/policy"
	"doot/internal/store"
	"doot/internal/web"
)

const shutdownTimeout = 5 * time.Second

// maxPendingApprovals bounds the temporary in-memory approval queue (task 9 replaces it).
const maxPendingApprovals = 100

// maxOpenPerCaller is how many of those one caller can have open at once, so
// one caller cannot keep everyone else out.
const maxOpenPerCaller = 20

// agentTimeout bounds one whole answer (all model turns). It must fit inside
// the server's write timeout with a margin; checkTimeouts enforces that.
const agentTimeout = agent.DefaultTimeout

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Asking and capture run on a person's own machine and need none of the
	// service's settings.
	if isLocalCommand(os.Args[1:]) {
		if err := runLocalCommand(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
			if !errors.Is(err, errNotAnswered) {
				fmt.Fprintln(os.Stderr, "doot:", err)
			}
			os.Exit(1)
		}
		return
	}

	env, err := config.LoadEnv(os.Getenv)
	// config check reports a bad environment itself, as a check result rather
	// than a failed start.
	if len(os.Args) > 2 && os.Args[1] == "config" && os.Args[2] == "check" {
		if err := configCheck(os.Args[3:], env, err, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "doot config check failed:", err)
			os.Exit(1)
		}
		return
	}
	if err != nil {
		fail(err)
	}
	if len(os.Args) > 1 {
		if err := runCLI(ctx, os.Args[1:], env, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "doot:", err)
			os.Exit(1)
		}
		return
	}
	ln, err := net.Listen("tcp", env.Addr)
	if err != nil {
		fail(err)
	}
	if err := run(ctx, env, ln); err != nil {
		fail(err)
	}
}

func fail(err error) {
	slog.Error("doot failed to start", "err", err)
	os.Exit(1)
}

// noCallers knows nobody, so every token is refused. The SQLite store that
// holds real callers arrives later; until then nothing can authenticate.
type noCallers struct{}

func (noCallers) CallerByTokenHash(context.Context, string) (store.Caller, error) {
	return store.Caller{}, store.ErrNotFound
}

// run validates the configuration, then serves the public A2A endpoint on ln
// and the owner's approval page on env.OwnerAddr until ctx is cancelled.
func run(ctx context.Context, env config.Env, ln net.Listener) error {
	// Validate everything that can fail before opening a second listener.
	if err := env.RequireServe(); err != nil {
		_ = ln.Close()
		return err
	}
	ownerLn, err := net.Listen("tcp", env.OwnerAddr)
	if err != nil {
		_ = ln.Close()
		return err
	}
	return runWith(ctx, env, ln, ownerLn)
}

// runWith is run with both listeners supplied. It closes them.
func runWith(ctx context.Context, env config.Env, ln, ownerLn net.Listener) error {
	defer ln.Close()
	defer ownerLn.Close()

	if err := env.RequireServe(); err != nil {
		return err
	}
	cfg, err := config.Load(env.TopicsPath)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, env.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()

	folders := make(map[string]string, len(cfg.Topics))
	for _, t := range cfg.Topics {
		folders[t.Name] = t.Folder
	}
	if err := checkTimeouts(agentTimeout, defaultTimeouts); err != nil {
		return err
	}
	if w := providerWarning(env.ModelProvider); w != "" {
		slog.Warn(w)
	}
	ag, err := agent.New(agent.Options{
		Provider: env.ModelProvider, Topics: folders, APIKey: env.ModelKey(), Model: env.Model,
		MaxRetries: 2, Timeout: agentTimeout,
	})
	if err != nil {
		return err
	}
	gate := policy.NewGate(db, cfg.Topics)
	queue := approval.NewQueue(maxPendingApprovals, a2aserver.DefaultTaskTTL, time.Now)
	queue.SetMaxPerCaller(maxOpenPerCaller)
	queue.SetRecorder(db) // owner decisions are written to the audit trail before they take effect
	if env.NotifyURL != "" {
		notifier, err := approval.NewWebhookNotifier(approval.NotifierOptions{
			URL: env.NotifyURL, OwnerURL: env.OwnerURL, Format: env.NotifyFormat,
			Details: env.NotifyDetails, Content: env.NotifyContent, Callers: db,
		})
		if err != nil {
			return err
		}
		if env.NotifyContent {
			slog.Warn("DOOT_NOTIFY_CONTENT is on: approval pings carry the question and draft (redacted and shortened); anyone who can read the notification channel can read them")
		}
		defer notifier.Close()
		queue.SetNotifier(notifier)
	} else if askWithoutNotifier(cfg.Topics, false) {
		slog.Warn("some topics wait for your approval but DOOT_NOTIFY_URL is not set; you will only see requests if you open the owner page")
	}

	handler, err := a2aserver.New(a2aserver.Options{
		Name:        "Doot",
		Description: "An agent that answers questions from its owner's shared notes, subject to the owner's approval.",
		Version:     version(),
		PublicURL:   env.PublicURL,
		Callers:     db,
		Gate:        gate,
		Skills:      gate,
		Answerer:    ag,
		Approvals:   approvalsAdapter{queue},
		Audit:       db,
		OwnerName:   env.OwnerName,
		RatePerHour: env.RatePerHour,
		Home:        homePage(env),
	})
	if err != nil {
		return err
	}
	ownerHandler, err := approval.NewHandler(queue, db, env.OwnerToken)
	if err != nil {
		return err
	}

	if !isLoopback(ownerLn.Addr()) {
		slog.Warn("the owner page is reachable beyond this machine; put it behind TLS", "addr", ownerLn.Addr().String())
	}
	servers := []*http.Server{newHTTPServer(handler, defaultTimeouts), newHTTPServer(ownerHandler, defaultTimeouts)}
	errc := make(chan error, len(servers))
	for i, l := range []net.Listener{ln, ownerLn} {
		go func(srv *http.Server, l net.Listener) { errc <- srv.Serve(l) }(servers[i], l)
	}
	slog.Info("doot starting", "addr", ln.Addr().String(), "owner_addr", ownerLn.Addr().String(),
		"public_url", env.PublicURL, "topics", len(cfg.Topics))

	var serveErr error
	select {
	case serveErr = <-errc:
	case <-ctx.Done():
	}
	slog.Info("doot stopping")
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) && serveErr == nil {
			serveErr = err
		}
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		return nil
	}
	return serveErr
}

func isLoopback(a net.Addr) bool {
	if t, ok := a.(*net.TCPAddr); ok {
		return t.IP.IsLoopback()
	}
	return false
}

// askWithoutNotifier reports whether the owner could miss requests: there is a
// topic that waits for approval and nothing to ping them.
func askWithoutNotifier(topics []config.Topic, notifierConfigured bool) bool {
	if notifierConfigured {
		return false
	}
	for _, t := range topics {
		if t.Mode == config.ModeAsk {
			return true
		}
	}
	return false
}

// providerWarning is logged at startup for providers whose terms need care.
// Google's free Gemini tier may use submitted content to improve its products
// and have people review it, which does not suit real private notes.
func providerWarning(provider string) string {
	if provider == "gemini" {
		return "Gemini is the model provider. On Google's free tier, questions and the notes the model reads may be used to improve Google products and reviewed by people. Use a paid key, or keep sensitive notes out, for real use."
	}
	return ""
}

// homePage is the public home page, or nil when DOOT_HOME_PAGE is off.
func homePage(env config.Env) http.Handler {
	if !env.HomePage {
		return nil
	}
	return web.Handler()
}
