package orch

// routine_api.go: the exported surface of the routine runtime (Phase 2) that
// httpapi codes against; the logic is in routine.go (RunRoutineNow lives there).

import (
	"context"
	"errors"

	"github.com/synus/hub/internal/contracts"
)

// ErrRoutinesUnavailable: the store does not implement contracts.RoutineStore.
var ErrRoutinesUnavailable = errors.New("routines are not available on this hub")

// CloudRunner starts a routine task on Synus cloud (httpapi implements it with
// the cloud agent). The task is already created (queued, NodeID "cloud") and
// its user message saved; Start resolves the model (task.Model "" or "auto" =
// Auto) and starts the run. An error means it could not start (the routine
// run is then recorded as skipped/failed with the error text).
type CloudRunner interface {
	StartRoutineTask(ctx context.Context, t contracts.Task) error
}

// RoutineRunInput is an out-of-schedule run (test run or trigger).
type RoutineRunInput struct {
	Kind      string // contracts.RunKindTest | contracts.RunKindTrigger
	TriggerID string // trigger runs
	EventID   string // trigger runs: the accepted TriggerEvent
	// Payload is the trigger body: UNTRUSTED, injected fenced as data.
	Payload string
}

// SetCloudRunner wires the cloud path for routines of cloud bots (nil = no cloud).
func (o *Orch) SetCloudRunner(c CloudRunner) {
	rt := o.rrt()
	rt.mu.Lock()
	rt.cloud = c
	rt.mu.Unlock()
}

// StartRoutines starts the routine ticker (once per Orch). It stops with Close.
func (o *Orch) StartRoutines() { o.startRoutines() }

// RoutineChanged is called after httpapi created or changed a routine: it
// emits routine_updated. (NextRunAt is computed by the caller with
// routinesched.Next before storing.)
func (o *Orch) RoutineChanged(ctx context.Context, r contracts.Routine) { o.routineChanged(ctx, r) }

// PostSystemLine posts a system line (Role system, AuthorKind system, Meta
// JSON of meta) into the bot's DM, creating the DM when the bot has none, and
// emits it. Used for "Created routine" (contracts.SystemMetaRoutineCreated).
func (o *Orch) PostSystemLine(ctx context.Context, userID, botID, content string, meta map[string]any) (contracts.Message, error) {
	return o.postSystemLine(ctx, userID, botID, content, meta)
}

// EnsureBotDMByID returns the bot's DM thread, creating it (and recording
// Bot.DMThreadID) when missing.
func (o *Orch) EnsureBotDMByID(ctx context.Context, userID, botID string) (contracts.Thread, error) {
	return o.ensureBotDM(ctx, userID, botID)
}
