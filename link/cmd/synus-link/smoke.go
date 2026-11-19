package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/synus/link/internal/config"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/update"
)

// cmdAgentSmoke is `synus-link agent-smoke`: the deep agent check the updater runs after a
// restart (update.AgentHealthy, then one minimal /v1/runs turn), for the installer and for
// operators. Exit 0 when the agent passed or the turn was skipped (no model, provider down),
// 1 when the agent is broken, 2 on bad usage.
func cmdAgentSmoke(paths config.Paths, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-smoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	timeout := fs.Duration("timeout", update.DefaultSmokeTimeout, "budget for the test run")
	wait := fs.Duration("wait", 0, "keep retrying the health checks this long first (after a restart)")
	skipHealth := fs.Bool("skip-health", false, "only run the test turn, not the /health checks")
	asJSON := fs.Bool("json", false, "print one JSON object")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return agentSmoke(ctx, hermes.FromHome(paths.Home, paths.AgentKeyFile()), *timeout, *wait, *skipHealth, *asJSON, stdout)
}

func agentSmoke(ctx context.Context, c *hermes.Client, timeout, wait time.Duration, skipHealth, asJSON bool, out io.Writer) int {
	type report struct {
		Health string `json:"health"`
		Error  string `json:"error,omitempty"`
		Smoke  string `json:"smoke,omitempty"`
		Reason string `json:"reason,omitempty"`
		Cause  string `json:"cause,omitempty"`
	}
	r := report{Health: "skipped"}
	emit := func(code int) int {
		if asJSON {
			b, _ := json.Marshal(r)
			fmt.Fprintln(out, string(b))
			return code
		}
		fmt.Fprintf(out, "health: %s", r.Health)
		if r.Error != "" {
			fmt.Fprintf(out, " (%s)", r.Error)
		}
		fmt.Fprintln(out)
		if r.Smoke != "" {
			fmt.Fprintf(out, "smoke: %s: %s", r.Smoke, r.Reason)
			if r.Cause != "" {
				fmt.Fprintf(out, " (%s)", r.Cause)
			}
			fmt.Fprintln(out)
		}
		return code
	}
	if !skipHealth {
		deadline := time.Now().Add(wait)
		for {
			err := update.AgentHealthy(ctx, c)
			if err == nil {
				r.Health = "ok"
				break
			}
			if ctx.Err() != nil || !time.Now().Before(deadline) {
				r.Health, r.Error = "failed", err.Error()
				return emit(1)
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}
	sr := update.AgentSmoke(ctx, c, timeout)
	r.Smoke, r.Reason = sr.Status, sr.Reason
	if sr.Cause != nil {
		r.Cause = sr.Cause.Error()
	}
	if sr.Failed() {
		return emit(1)
	}
	return emit(0)
}
