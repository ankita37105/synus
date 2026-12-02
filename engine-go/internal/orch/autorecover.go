package orch

// autorecover.go: a chat turn on the Auto model that failed because of the
// model or its provider (rate limit, used-up quota, outage, a refused
// parameter, an empty reply) is not left as a red error. The hub starts a
// recovery turn on the same thread a few seconds later: Auto re-picks the
// model (the failed key is cooling, so another provider is chosen) and the
// agent continues the user's request where it stopped. At most
// autoRecoverMax recoveries per thread within autoRecoverWindow and
// autoRecoverUserMax per user within autoRecoverUserWindow; after that the
// failure stays visible. Bypass chats, suspended or over-budget users get no
// unattended resume. Mission cycles have their own retry (failures.go).

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

const (
	autoRecoverMax    = 2
	autoRecoverWindow = 30 * time.Minute
	// autoRecoverUserMax caps recoveries per user across all threads per
	// autoRecoverUserWindow, so many failing chats cannot burn the user's quota.
	autoRecoverUserMax    = 6
	autoRecoverUserWindow = time.Hour
	// autoRecoverSweepEvery is how often old entries are dropped from recoverRT.
	autoRecoverSweepEvery = time.Minute
	// RecoveryTitlePrefix starts the title of a hub-started recovery turn.
	RecoveryTitlePrefix = "Continuing after a model error: "
	// recoveryMarker starts Task.Prompt of a recovery turn (IsRecoveryTask).
	recoveryMarker = "[Synus recovery] "
)

// autoRecoverDelays is the wait before the 1st, 2nd... recovery.
var autoRecoverDelays = []time.Duration{5 * time.Second, 30 * time.Second}

type recoverState struct {
	mu        sync.Mutex
	tries     map[string][]time.Time // thread key -> recent recovery starts
	userTries map[string][]time.Time // user -> recent recovery starts, all threads
	lastSweep time.Time
}

var recoverRT recoverState

// IsRecoveryTask reports whether t is a hub-started recovery turn.
func IsRecoveryTask(t contracts.Task) bool {
	return t.ParentTaskID == "" && strings.HasPrefix(t.Prompt, recoveryMarker)
}

// recoverExcluded: errors that are never the model's fault, even when they
// also look like a provider failure (a stop, a dead server, a spent cap).
var recoverExcluded = []string{"stopped", "cancel", "offline", "chat was deleted", "could not save",
	"no model key", "choose a model", "budget", "spending limit", "suspended",
	"daily model limit"}

// recoverStrong: substrings (lower case) that identify a model or provider
// failure by themselves (provider vocabulary a shell or an app does not use).
var recoverStrong = []string{
	// rate limit, quota
	"rate limit", "rate-limit", "rate_limit", "ratelimit", "quota", "too many requests",
	"request limit", "usage limit", "limit reached", "resource_exhausted", "resource exhausted",
	// overload and gateways of the provider
	"overloaded", "bad gateway", "gateway timeout",
	// empty or broken reply (Hermes: "<label> didn't answer after N attempts")
	"empty response", "empty reply", "empty or broken", "didn't answer", "did not answer", "invalid response",
	// provider 400/422 about the model or its parameters
	"chat_template_kwargs", "reasoning_effort", "unsupported parameter", "unsupported value",
	"unknown parameter", "unrecognized request argument", "model not found", "model_not_found",
	"model does not exist", "isn't available on", "context length", "context_length", "context window",
	"maximum context", "max_tokens", "max_completion_tokens",
	// transport cut mid-reply
	"connection reset", "connection aborted", "unexpected eof", "econnreset", "stream closed",
	"stream dropped", "stream ended",
	// the provider's content filter
	"content filter", "content_filter", "content policy", "content_policy", "usage policy", "safety filter",
	"safety system", "refused this request",
	// the label Hermes and the hub use for the Auto route
	"your model keys",
}

// recoverWeak: generic words that also appear in tool and shell failures
// ("command timed out", "app unavailable"). They count only next to a
// model/provider phrase (recoverModelCtxRE).
var recoverWeak = []string{
	"server error", "internal error", "internal server", "unavailable", "timeout", "timed out", "deadline",
	"temporarily", "upstream", "service error", "no content", "no response", "returned nothing",
	"reasoning", "effort", "thinking", "moderation",
	"connection refused", "connection closed", "connection error", "broken pipe", "tls handshake", "no such host",
}

var (
	// recoverModelCtxRE: the message names the model or its provider.
	recoverModelCtxRE = regexp.MustCompile(`\b(models?|providers?|llm|openai|anthropic|openrouter|gemini|deepseek|mistral|groq|xai|synus|ai service|rate-limited)\b`)
	// recoverHTTPRE: the hub/Hermes status form "HTTP 429: ..." / "HTTP 503 ..." at the start.
	recoverHTTPRE = regexp.MustCompile(`^http[ /]?(429|50[0-9]|52[0-9]|53[0-9])\b`)
	// recoverStatusRE: an HTTP 429 or 5xx status as a whole number (needs the model context).
	recoverStatusRE = regexp.MustCompile(`\b(429|50[0-9]|52[0-9]|53[0-9])\b`)
	recoverEOFRE    = regexp.MustCompile(`\beof\b`)
	// recoverTooBigRE: "too long"/"too large" about the prompt, not a name or a file.
	recoverTooBigRE = regexp.MustCompile(`(too long|too large|too big|exceed).*(context|token|prompt|conversation|input)|(context|token|prompt|conversation|input).*(too long|too large|too big|exceed)`)
)

// recoverableFailure: the error came from the model or its provider, not from
// the user (stop), the server (offline, deleted chat), the account (budget,
// suspension), a tool or command the agent ran, or the hub. Task carries no
// structured failure code, so the text is matched: provider-only vocabulary
// alone, generic words only together with a model/provider phrase.
func recoverableFailure(msg string) bool {
	m := strings.ToLower(strings.TrimSpace(msg))
	if m == "" {
		return false
	}
	for _, p := range recoverExcluded {
		if strings.Contains(m, p) {
			return false
		}
	}
	for _, p := range recoverStrong {
		if strings.Contains(m, p) {
			return true
		}
	}
	if m == "eof" || recoverHTTPRE.MatchString(m) {
		return true
	}
	if !recoverModelCtxRE.MatchString(m) {
		return false
	}
	for _, p := range recoverWeak {
		if strings.Contains(m, p) {
			return true
		}
	}
	return recoverStatusRE.MatchString(m) || recoverEOFRE.MatchString(m) || recoverTooBigRE.MatchString(m)
}

// sweepLocked drops entries older than their window (at most once per
// autoRecoverSweepEvery), so abandoned threads do not leak. recoverRT.mu must be held.
func (r *recoverState) sweepLocked(now time.Time) {
	if now.Sub(r.lastSweep) < autoRecoverSweepEvery {
		return
	}
	r.lastSweep = now
	for k, ts := range r.tries {
		if kept := within(ts, now, autoRecoverWindow); len(kept) == 0 {
			delete(r.tries, k)
		} else {
			r.tries[k] = kept
		}
	}
	for k, ts := range r.userTries {
		if kept := within(ts, now, autoRecoverUserWindow); len(kept) == 0 {
			delete(r.userTries, k)
		} else {
			r.userTries[k] = kept
		}
	}
}

// within returns the times of ts that are younger than window.
func within(ts []time.Time, now time.Time, window time.Duration) []time.Time {
	var out []time.Time
	for _, at := range ts {
		if now.Sub(at) < window {
			out = append(out, at)
		}
	}
	return out
}

// reserveRecovery books a recovery for the thread and the user; n is the
// number of earlier recoveries on the thread in the window. ok=false: a cap
// is reached and nothing is booked.
func reserveRecovery(userID, key string, now time.Time) (n int, ok bool) {
	recoverRT.mu.Lock()
	defer recoverRT.mu.Unlock()
	if recoverRT.tries == nil {
		recoverRT.tries = map[string][]time.Time{}
	}
	if recoverRT.userTries == nil {
		recoverRT.userTries = map[string][]time.Time{}
	}
	recoverRT.sweepLocked(now)
	recent := within(recoverRT.tries[key], now, autoRecoverWindow)
	userRecent := within(recoverRT.userTries[userID], now, autoRecoverUserWindow)
	if len(recent) >= autoRecoverMax || len(userRecent) >= autoRecoverUserMax {
		return len(recent), false
	}
	recoverRT.tries[key] = append(recent, now)
	recoverRT.userTries[userID] = append(userRecent, now)
	return len(recent), true
}

// peekRecovery is reserveRecovery without booking: it tells the delay slot n
// and whether a cap is already reached. The quota is only booked by
// launchRecovery once the recovery really starts.
func peekRecovery(userID, key string, now time.Time) (n int, ok bool) {
	recoverRT.mu.Lock()
	defer recoverRT.mu.Unlock()
	recent := within(recoverRT.tries[key], now, autoRecoverWindow)
	userRecent := within(recoverRT.userTries[userID], now, autoRecoverUserWindow)
	return len(recent), len(recent) < autoRecoverMax && len(userRecent) < autoRecoverUserMax
}

// recoveryBlocked: the thread or account must not get an unattended resume.
// Bypass chats run side effects (messages, payments, deploys) without asking,
// so a blind resume could repeat one; a suspended or over-budget user gets none.
func (o *Orch) recoveryBlocked(ctx context.Context, t contracts.Task) bool {
	if o.ThreadApprovals(ctx, t.UserID, t.ThreadID) == wire.ApprovalsBypass {
		return true
	}
	return o.RecoverAllowed != nil && !o.RecoverAllowed(ctx, t.UserID)
}

// maybeAutoRecover runs after a top-level task finished. wasAuto: its run
// carried the Auto roster.
func (o *Orch) maybeAutoRecover(ctx context.Context, t contracts.Task, wasAuto bool) {
	if t.ParentTaskID != "" || t.ThreadID == "" || t.NodeID == cloudNodeID {
		return
	}
	key := threadKey(t.UserID, t.ThreadID)
	now := time.Now()
	if t.Status == contracts.TaskDone {
		recoverRT.mu.Lock()
		delete(recoverRT.tries, key)
		recoverRT.sweepLocked(now)
		recoverRT.mu.Unlock()
		return
	}
	if t.Status != contracts.TaskFailed || !wasAuto || !recoverableFailure(t.Error) {
		return
	}
	if t.Origin != "" && t.Origin != contracts.OriginUser {
		return // routines and bot-to-bot messages report their own failures
	}
	if o.MissionActive(ctx, t.UserID, t.ThreadID) {
		return // the mission retries on its own
	}
	if o.recoveryBlocked(ctx, t) {
		return
	}
	n, ok := peekRecovery(t.UserID, key, now)
	if !ok {
		return
	}
	delay := autoRecoverDelays[min(n, len(autoRecoverDelays)-1)]
	if o.RecoverDelay != nil {
		delay = o.RecoverDelay(n)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	o.launchRecovery(ctx, t)
}

// launchRecovery starts the recovery turn for failed task t.
func (o *Orch) launchRecovery(ctx context.Context, t contracts.Task) {
	unlock, locked := o.tryLockThread(ctx, t.UserID, t.ThreadID)
	if !locked {
		return // a message or mission cycle is starting a run on the thread; that run carries on
	}
	defer unlock()
	lctx := context.WithValue(ctx, heldThreadKey{}, threadKey(t.UserID, t.ThreadID))
	if o.threadBusy(lctx, t.UserID, t.ThreadID) {
		return // the user sent something meanwhile; that run carries on
	}
	if last, ok := o.lastThreadTask(lctx, t.UserID, t.ThreadID, ""); ok && last.ID != t.ID {
		return // a newer turn exists; do not resume an old one
	}
	if o.recoveryBlocked(lctx, t) {
		return // Bypass was switched on, or the account was suspended / used up its budget meanwhile
	}
	thread, err := o.st.GetThread(lctx, t.UserID, t.ThreadID)
	if err != nil {
		return
	}
	node, err := o.st.GetNode(lctx, t.UserID, t.NodeID)
	if errors.Is(err, contracts.ErrNotFound) || err != nil {
		return
	}
	pick, ok := o.autoFor(lctx, ResolveIn{UserID: t.UserID, Model: llm.AutoModel, Text: t.Title, Mode: t.Mode}, node)
	if !ok {
		return
	}
	// every check passed: only now does the recovery use up quota
	if _, ok := reserveRecovery(t.UserID, threadKey(t.UserID, t.ThreadID), time.Now()); !ok {
		return
	}
	title := t.Title
	if !strings.HasPrefix(title, RecoveryTitlePrefix) {
		title = RecoveryTitlePrefix + title
	}
	task, err := o.st.CreateTask(lctx, contracts.Task{
		ID: randomHex(16), UserID: t.UserID, ThreadID: t.ThreadID, NodeID: t.NodeID,
		Title: clip(title, 200), Status: contracts.TaskQueued, Mode: t.Mode,
		Model: pick.model, ModelSecretID: pick.secret.ID, ProjectID: thread.ProjectID,
		Prompt: recoveryPrompt(t.Error), BotID: t.BotID, Origin: contracts.OriginUser,
	})
	if err != nil {
		log.Printf("orch: recovery task for %s: %v", t.ThreadID, err)
		return
	}
	wt := wire.TaskOf(task)
	wt.Auto = true
	o.link.Emit(lctx, t.UserID, t.ThreadID, wire.KindTaskUpdate, wt)
	if _, err := o.LaunchWith(lctx, task, RunOptions{Models: pick.roster}); err != nil {
		log.Printf("orch: launch recovery for %s: %v", t.ThreadID, err)
	}
}

// recoveryPrompt is the user turn of a recovery run (no bubble is stored).
func recoveryPrompt(errMsg string) string {
	return fmt.Sprintf("%sYour previous turn was cut off by a model provider error (%s). Synus has switched you to another model. "+
		"Continue the user's last request from where you stopped. FIRST check what already happened (the conversation, files, "+
		"and the state of anything external) before doing anything. Never repeat an action that may already have taken effect "+
		"(a message or email sent, a payment, a deploy, a delete, a booking) unless you have confirmed it did not happen; "+
		"if you cannot confirm, ask the user. Do not redo finished work, and do not mention this error unless it still blocks you.",
		recoveryMarker, clip(strings.TrimSpace(errMsg), 300))
}
