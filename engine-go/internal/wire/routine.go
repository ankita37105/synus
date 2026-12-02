package wire

import (
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/usererr"
)

// Routines (Phase 2 of the bot-first plan): hub-scheduled runs of a bot.

// KindRoutineReport (node -> hub, consumed): RoutineReport. The link sends it
// when the run ends if the agent ran `synus-routine quiet` (file drop in
// ~/.synus/routines/<report key>.json, like synus-mission).
const KindRoutineReport = "routine_report"

// RoutineReport kinds.
const (
	RoutineReportQuiet = "quiet" // nothing worth telling the user
)

// MaxRoutineReasonChars caps RoutineReport.Reason.
const MaxRoutineReasonChars = 500

// RunRoutine is run.routine (nodes with CapRoutines).
type RunRoutine struct {
	RoutineID string `json:"routine_id"`
	RunID     string `json:"run_id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"` // scheduled | test | trigger
	// ReportKey is the key synus-routine writes under (task id + a nonce, so a
	// run cannot report for another one). The link fills it into the run
	// instructions and only accepts a report file with this key.
	ReportKey string `json:"report_key"`
}

// RoutineReport is the payload of a routine_report event.
type RoutineReport struct {
	TaskID string `json:"task_id"`
	Kind   string `json:"kind"`             // RoutineReportQuiet
	Reason string `json:"reason,omitempty"` // <= MaxRoutineReasonChars, untrusted
}

// Live event kinds (hub -> clients, user-wide: thread "").
const (
	KindRoutineUpdated = "routine_updated" // {routine: Routine}
	KindRoutineDeleted = "routine_deleted" // {id}
	KindRoutineRun     = "routine_run"     // {run: RoutineRun}
)

// Routine is the API/live view of contracts.Routine (docs/SYNUS-API.md).
type Routine struct {
	ID          string                      `json:"id"`
	BotID       string                      `json:"bot_id"`
	Name        string                      `json:"name"`
	Instruction string                      `json:"instruction"`
	Schedules   []contracts.RoutineSchedule `json:"schedules"`
	Enabled     bool                        `json:"enabled"`
	Quiet       bool                        `json:"quiet"` // the run may answer [quiet] when nothing is worth reporting
	CreatedBy   string                      `json:"created_by"`
	ThreadID    string                      `json:"thread_id,omitempty"`
	NextRunAt   *string                     `json:"next_run_at"` // RFC3339 UTC, null = not scheduled
	LastRunAt   *string                     `json:"last_run_at"`
	LegacyJobID string                      `json:"legacy_job_id,omitempty"`
	CreatedAt   string                      `json:"created_at"`
	UpdatedAt   string                      `json:"updated_at"`
	Runs        []RoutineRun                `json:"runs,omitempty"`
}

// RoutineRun is the API/live view of contracts.RoutineRun.
type RoutineRun struct {
	ID         string  `json:"id"`
	RoutineID  string  `json:"routine_id"`
	BotID      string  `json:"bot_id"`
	Kind       string  `json:"kind"`
	State      string  `json:"state"`
	Outcome    string  `json:"outcome"`
	Summary    string  `json:"summary"`
	TaskID     string  `json:"task_id,omitempty"`
	ThreadID   string  `json:"thread_id,omitempty"`
	TriggerID  string  `json:"trigger_id,omitempty"`
	StartedAt  string  `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
}

// Trigger is the API view of contracts.Trigger (never the token or secret).
type Trigger struct {
	ID          string  `json:"id"`
	RoutineID   string  `json:"routine_id"`
	Kind        string  `json:"kind"`
	Name        string  `json:"name"`
	TokenHint   string  `json:"token_hint"`
	HasSecret   bool    `json:"has_secret"`
	Enabled     bool    `json:"enabled"`
	PerHour     int     `json:"per_hour"`
	LastFiredAt *string `json:"last_fired_at"`
	CreatedAt   string  `json:"created_at"`
}

func msTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func msTimePtr(ms int64) *string {
	if ms <= 0 {
		return nil
	}
	s := msTime(ms)
	return &s
}

// RoutineOf converts a stored routine (runs not filled).
func RoutineOf(r contracts.Routine) Routine {
	sch := r.Schedules
	if sch == nil {
		sch = []contracts.RoutineSchedule{}
	}
	return Routine{ID: r.ID, BotID: r.BotID, Name: r.Name, Instruction: r.Instruction, Schedules: sch,
		Enabled: r.Enabled, Quiet: !r.AlwaysReport, CreatedBy: r.CreatedBy, ThreadID: r.ThreadID,
		NextRunAt: msTimePtr(r.NextRunAt), LastRunAt: msTimePtr(r.LastRunAt), LegacyJobID: r.LegacyJobID,
		CreatedAt: msTime(r.CreatedAt), UpdatedAt: msTime(r.UpdatedAt)}
}

// RoutineRunOf converts a stored run; threadID is the routine's hidden thread.
func RoutineRunOf(x contracts.RoutineRun, threadID string) RoutineRun {
	return RoutineRun{ID: x.ID, RoutineID: x.RoutineID, BotID: x.BotID, Kind: x.Kind, State: x.State,
		Outcome: x.Outcome, Summary: runSummary(x), TaskID: x.TaskID, ThreadID: threadID, TriggerID: x.TriggerID,
		StartedAt: msTime(x.StartedAt), FinishedAt: msTimePtr(x.FinishedAt)}
}

// TriggerOf converts a stored trigger.
func TriggerOf(t contracts.Trigger) Trigger {
	per := t.PerHour
	if per <= 0 {
		per = contracts.DefaultTriggerPerHour
	}
	return Trigger{ID: t.ID, RoutineID: t.RoutineID, Kind: t.Kind, Name: t.Name, TokenHint: t.TokenHint,
		HasSecret: t.Secret != "", Enabled: t.Enabled, PerHour: per, LastFiredAt: msTimePtr(t.LastFiredAt),
		CreatedAt: msTime(t.CreatedAt)}
}

// runSummary is the run text for the browser: a failed or skipped run keeps its
// reason unless that reason is a model/provider error (then a calm sentence).
// A finished run's own result text is never rewritten.
func runSummary(x contracts.RoutineRun) string {
	if x.Outcome == contracts.OutcomeFailed || x.Outcome == contracts.OutcomeSkipped {
		return usererr.SafeNeutral(x.Summary)
	}
	return x.Summary
}
