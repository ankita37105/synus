package orch

// autorecover.go: a chat turn on the Auto model that failed because of the
// model or its provider (rate limit, used-up quota, outage, a refused
// parameter, an empty reply) is not left as a red error. The hub starts a
// recovery turn on the same thread a few seconds later: Auto re-picks the
// model (the failed key is cooling, so another provider is chosen) and the
// agent continues the user's request where it stopped. At most
// autoRecoverMax recoveries per thread within autoRecoverWindow; after that
// the failure stays visible. Mission cycles have their own retry (failures.go).

import (
	"context"
	"errors"
	"fmt"
	"log"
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
	// RecoveryTitlePrefix starts the title of a hub-started recovery turn.
	RecoveryTitlePrefix = "Continuing after a model error: "
	// recoveryMarker starts Task.Prompt of a recovery turn (IsRecoveryTask).
	recoveryMarker = "[Synus recovery] "
)

// autoRecoverDelays is the wait before the 1st, 2nd... recovery.
var autoRecoverDelays = []time.Duration{5 * time.Second, 30 * time.Second}

type recoverState struct {
	mu    sync.Mutex
	tries map[string][]time.Time // thread key -> recent recovery starts
}

var recoverRT recoverState

// IsRecoveryTask reports whether t is a hub-started recovery turn.
func IsRecoveryTask(t contracts.Task) bool {
	return t.ParentTaskID == "" && strings.HasPrefix(t.Prompt, recoveryMarker)
}

// recoverableFailure: the error came from the model or its provider, not from
// the user (stop), the server (offline, deleted chat) or the hub.
func recoverableFailure(msg string) bool {
	m := strings.ToLower(strings.TrimSpace(msg))
	if m == "" {
		return false
	}
	for _, p := range []string{"stopped", "cancel", "offline", "chat was deleted", "could not save", "not found",
		"no model key", "choose a model", "budget", "spending limit", "suspended"} {
		if strings.Contains(m, p) {
			return false
		}
	}
	return true
}

// maybeAutoRecover runs after a top-level task finished. wasAuto: its run
// carried the Auto roster.
func (o *Orch) maybeAutoRecover(ctx context.Context, t contracts.Task, wasAuto bool) {
	if t.ParentTaskID != "" || t.ThreadID == "" || t.NodeID == cloudNodeID {
		return
	}
	key := threadKey(t.UserID, t.ThreadID)
	if t.Status == contracts.TaskDone {
		recoverRT.mu.Lock()
		delete(recoverRT.tries, key)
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
	now := time.Now()
	recoverRT.mu.Lock()
	if recoverRT.tries == nil {
		recoverRT.tries = map[string][]time.Time{}
	}
	recent := recoverRT.tries[key][:0:0]
	for _, at := range recoverRT.tries[key] {
		if now.Sub(at) < autoRecoverWindow {
			recent = append(recent, at)
		}
	}
	n := len(recent)
	if n >= autoRecoverMax {
		recoverRT.tries[key] = recent
		recoverRT.mu.Unlock()
		return
	}
	recoverRT.tries[key] = append(recent, now)
	recoverRT.mu.Unlock()
	delay := autoRecoverDelays[min(n, len(autoRecoverDelays)-1)]
	if o.RecoverDelay != nil {
		delay = o.RecoverDelay(n)
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(delay):
	}
	o.launchRecovery(ctx, t)
}

// launchRecovery starts the recovery turn for failed task t.
func (o *Orch) launchRecovery(ctx context.Context, t contracts.Task) {
	lctx, unlock := o.LockThread(ctx, t.UserID, t.ThreadID)
	defer unlock()
	if o.threadBusy(lctx, t.UserID, t.ThreadID) {
		return // the user sent something meanwhile; that run carries on
	}
	if last, ok := o.lastThreadTask(lctx, t.UserID, t.ThreadID, ""); ok && last.ID != t.ID {
		return // a newer turn exists; do not resume an old one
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
		"Continue the user's last request from exactly where you stopped: check what is already done, do not redo finished work, "+
		"and do not mention this error unless it still blocks you.", recoveryMarker, clip(strings.TrimSpace(errMsg), 300))
}
