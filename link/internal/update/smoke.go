package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/synus/link/internal/hermes"
)

// Smoke run outcomes (SmokeResult.Status, sent to the hub as "smoke" in the update ack).
const (
	SmokePassed  = "passed"
	SmokeSkipped = "skipped"
	SmokeFailed  = "failed"
)

// DefaultSmokeTimeout bounds the whole smoke run (admission, model answer, events).
const DefaultSmokeTimeout = 90 * time.Second

// SmokeResult is the outcome of the post-update smoke run. Reason is a fixed, hub-safe
// phrase (L4: no paths, agent error text or model output); Cause is the detailed error
// for the journal only.
type SmokeResult struct {
	Status string
	Reason string
	Cause  error
}

// Failed reports whether the smoke run proved the agent broken.
func (r SmokeResult) Failed() bool { return r.Status == SmokeFailed }

// Smoker is implemented by an Env that can run a real agent turn after the health checks.
type Smoker interface {
	Smoke(ctx context.Context) SmokeResult
}

// Smoke runs the post-update smoke run against the agent (see AgentSmoke).
func (o *OSEnv) Smoke(ctx context.Context) SmokeResult {
	return AgentSmoke(ctx, o.Agent, DefaultSmokeTimeout)
}

// Smoke runs the post-update smoke run against the agent (see AgentSmoke).
func (s *SpoolEnv) Smoke(ctx context.Context) SmokeResult {
	return AgentSmoke(ctx, s.Agent, DefaultSmokeTimeout)
}

const (
	smokeInput        = "Reply with the single word OK."
	smokeInstructions = "This is an automatic health check after a software update. " +
		"Reply with exactly the word OK. Do not call any tools."
)

func skipped(reason string, cause error) SmokeResult {
	return SmokeResult{Status: SmokeSkipped, Reason: reason, Cause: cause}
}

func failed(reason string, cause error) SmokeResult {
	return SmokeResult{Status: SmokeFailed, Reason: reason, Cause: cause}
}

// SmokeDisabled reports whether SYNUS_AGENT_SMOKE turns the smoke run off (0/false/off/no).
func SmokeDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SYNUS_AGENT_SMOKE"))) {
	case "0", "false", "off", "no":
		return true
	}
	return false
}

// AgentSmoke proves that the agent can run a real turn: it starts a minimal /v1/runs run
// (no tools asked for) and waits for run.completed. It runs once, after AgentHealthy passed.
//
// It only fails when the agent itself is broken: the run API errors (5xx), the run fails with
// a code error (import/attribute/type errors and the like), the event stream and status
// both fail, or the run is never picked up. Everything that is about the model rather than
// the bundle is "skipped", so a node without a model key, a provider outage or rate limit
// never rolls an update back: no model configured (readiness "model" degraded), missing or
// rejected credentials, provider errors, a busy agent, an agent without /v1/runs, a run that
// is still waiting on the model at the deadline.
func AgentSmoke(ctx context.Context, c *hermes.Client, timeout time.Duration) SmokeResult {
	if c == nil {
		return skipped("no agent client configured", nil)
	}
	if SmokeDisabled() {
		return skipped("disabled on this server", nil)
	}
	if timeout <= 0 {
		timeout = DefaultSmokeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if noModelConfigured(ctx, c) {
		return skipped("no model configured", nil)
	}

	runID, err := c.StartRun(ctx, hermes.RunRequest{Input: smokeInput, Instructions: smokeInstructions})
	if err != nil {
		return classifyStartError(ctx, err)
	}

	var (
		terminal string // run.completed / run.failed / ...
		errText  string
		progress bool // the agent picked the run up (any event beyond run.queued)
		asked    bool // the model asked for an approval or a clarification
	)
	streamErr := c.Stream(ctx, runID, -1, func(ev hermes.Event) bool {
		switch ev.Name {
		case "run.completed", "run.failed", "run.cancelled", "run.interrupted":
			terminal, errText = ev.Name, ev.Str("error")
			return false
		case "approval.request", "clarify.request":
			asked = true
			return false
		case "run.queued", "":
		default:
			progress = true
		}
		return true
	})
	if terminal == "" && !asked {
		// The stream ended early (or never opened): the pollable status decides.
		terminal, errText, progress = pollRun(ctx, c, runID, progress)
	}
	if terminal == "" || asked {
		stopRun(c, runID)
	}
	switch {
	case asked:
		return SmokeResult{Status: SmokePassed, Reason: "the model answered (it asked for a tool; the run was stopped)"}
	case terminal == "run.completed":
		return SmokeResult{Status: SmokePassed, Reason: "a test run completed"}
	case terminal == "run.failed":
		return classifyRunError(errText)
	case terminal == "run.cancelled" || terminal == "run.interrupted":
		return skipped("the test run was interrupted", errors.New(terminal))
	case progress:
		return skipped("the model did not answer in time", fmt.Errorf("no terminal event within %s (stream: %v)", timeout, streamErr))
	default:
		return failed("the agent did not start the test run", fmt.Errorf("run %s not picked up within %s (stream: %v)", runID, timeout, streamErr))
	}
}

// noModelConfigured reads readiness.checks.model from /health/detailed. An agent that does
// not report readiness, or any read error, is not "unconfigured" (the run decides).
func noModelConfigured(ctx context.Context, c *hermes.Client) bool {
	var det struct {
		Readiness struct {
			Checks map[string]struct {
				Status string `json:"status"`
			} `json:"checks"`
		} `json:"readiness"`
	}
	code, err := agentGET(ctx, c, "/health/detailed", 5*time.Second, &det)
	if err != nil || code/100 != 2 {
		return false
	}
	m, ok := det.Readiness.Checks["model"]
	return ok && strings.EqualFold(m.Status, "degraded")
}

// pollRun polls GET /v1/runs/{id} until a final status or ctx ends.
func pollRun(ctx context.Context, c *hermes.Client, runID string, progress bool) (terminal, errText string, picked bool) {
	picked = progress
	for {
		if st, err := c.Status(ctx, runID); err == nil {
			s, _ := st["status"].(string)
			if s != "" && s != "queued" {
				picked = true
			}
			if hermes.Terminal(s) {
				e, _ := st["error"].(string)
				return "run." + s, e, picked
			}
		}
		select {
		case <-ctx.Done():
			return "", "", picked
		case <-time.After(time.Second):
		}
	}
}

// stopRun stops an unfinished smoke run so it does not keep the agent busy.
func stopRun(c *hermes.Client, runID string) {
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.Stop(sctx, runID)
}

func classifyStartError(ctx context.Context, err error) SmokeResult {
	var ae *hermes.APIError
	if errors.As(err, &ae) {
		switch {
		case ae.Status == 404 || ae.Status == 405:
			return skipped("this agent version has no runs API", err)
		case ae.Status == 429 || ae.Status == 409 || ae.Status == 503:
			return skipped("the agent is busy", err)
		case ae.Status == 400 && (ae.Code == "missing_model" || modelProblem(ae.Message)):
			return skipped("no model available", err)
		case ae.Status == 401 || ae.Status == 403:
			// The link's agent key is wrong: the health checks already passed with it, so this
			// is a key rotation race, not a broken bundle.
			return skipped("the agent refused the test run's key", err)
		}
		return failed("the agent rejected the test run", err)
	}
	if ctx.Err() != nil {
		return failed("the agent did not accept the test run in time", err)
	}
	return failed("could not reach the agent runs API", err)
}

// codeErrorMarkers are signs of a broken bundle, checked before the model markers: an
// ImportError mentioning a provider module is still a broken bundle.
var codeErrorMarkers = []string{
	"modulenotfounderror", "importerror", "no module named", "attributeerror", "nameerror",
	"typeerror", "syntaxerror", "indentationerror", "keyerror", "traceback", "is not defined",
	"unexpected keyword argument", "positional argument",
}

// modelMarkers are signs that the model (provider, key, quota, network to the provider)
// is the problem, not the agent code.
var modelMarkers = []string{
	"provider", "api key", "api_key", "credential", "not configured", "no model", "model not",
	"unauthorized", "authentication", "auth failed", "invalid key", "401", "403", "429",
	"rate limit", "rate-limit", "ratelimit", "quota", "insufficient", "billing", "credit",
	"overloaded", "unavailable", "502", "503", "504", "500", "timed out", "timeout",
	"connection", "connect", "network", "dns", "upstream", "sign in", "log in", "login",
}

func modelProblem(msg string) bool {
	m := strings.ToLower(msg)
	for _, k := range modelMarkers {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}

func classifyRunError(errText string) SmokeResult {
	m := strings.ToLower(errText)
	for _, k := range codeErrorMarkers {
		if strings.Contains(m, k) {
			return failed("the test run failed with an agent error", errors.New(errText))
		}
	}
	if modelProblem(m) {
		return skipped("no model available", errors.New(errText))
	}
	return failed("the test run failed", errors.New(firstNonEmpty(errText, "run.failed without an error")))
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
