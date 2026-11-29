package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"doot/internal/config"
)

// healthcheckTimeout bounds one probe, so a hung server cannot pile up stuck probes.
const healthcheckTimeout = 3 * time.Second

// healthcheck asks the local service for its public agent card and succeeds only
// on a plain 200. It exists because the production image has no shell and no curl,
// so a container health check has nothing else to run. It needs no secrets.
func healthcheck(ctx context.Context, args []string, env config.Env, stdout, stderr io.Writer) error {
	fs := newFlags("healthcheck", stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	host, port, err := net.SplitHostPort(env.Addr)
	if err != nil {
		return errors.New("healthcheck: DOOT_ADDR is not a host:port address")
	}
	switch host { // a service listening on every interface is probed locally
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}

	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+net.JoinHostPort(host, port)+"/.well-known/agent-card.json", nil)
	if err != nil {
		return err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("healthcheck: the service did not answer")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: unhealthy (status %d)", resp.StatusCode)
	}
	fmt.Fprintln(stdout, "ok")
	return nil
}
