package contracts

import "context"

// Routines (Phase 2 of the bot-first plan) and event triggers.
//
// A routine is a hub-owned scheduled job of one bot: an instruction plus one or
// more cron schedules (5-field, with an IANA timezone). The hub ticker
// (orch/routine.go) runs a due routine as a task with Origin OriginRoutine in
// the routine's hidden ThreadKindRoutine thread, each run a fresh agent
// session. A non-quiet result is posted into the bot's DM; a quiet one is only
// recorded. Triggers (webhooks) fire a routine on an external event.
//
// Both stores implement RoutineStore (store/pg and store); conformance tests
// in store/storetest/routines.go. Callers type-assert (it is not part of Store).

// Routine creators (Routine.CreatedBy).
const (
	RoutineByUser = "user"
	RoutineByBot  = "bot"
)

// Routine run kinds (RoutineRun.Kind).
const (
	RunKindScheduled = "scheduled"
	RunKindTest      = "test"
	RunKindTrigger   = "trigger"
)

// Routine run states (RoutineRun.State).
const (
	RunStateRunning = "running" // a task was (or is being) started
	RunStateDone    = "done"    // final; Outcome is set
)

// Routine run outcomes (RoutineRun.Outcome, set when State is RunStateDone).
const (
	OutcomeQuiet   = "quiet"   // nothing worth telling: recorded, not posted
	OutcomePosted  = "posted"  // the result was posted into the bot's DM
	OutcomeFailed  = "failed"  // the run failed (Summary has the reason)
	OutcomeSkipped = "skipped" // not run (Summary has the reason: server offline, ...)
)

// Trigger kinds (Trigger.Kind).
const (
	TriggerWebhook = "webhook"
)

// Trigger event statuses (TriggerEvent.Status).
const (
	TriggerAccepted     = "accepted"      // fired a run
	TriggerDuplicate    = "duplicate"     // same dedupe key seen before
	TriggerRateLimited  = "rate_limited"  // over the trigger's hourly cap
	TriggerBadSignature = "bad_signature" // HMAC check failed
	TriggerDisabled     = "disabled"      // trigger or routine is off
)

// Caps enforced by the stores (longer values are clipped) and the API (rejected).
const (
	MaxRoutineName        = 80
	MaxRoutineInstruction = 8000
	MaxRoutineSchedules   = 8
	MaxRoutineRunSummary  = 4000
	MaxTriggerPayload     = 16 << 10 // stored and injected payload bytes
	DefaultTriggerPerHour = 30
	MaxTriggerPerHour     = 600
)

// RoutineSchedule is one cron schedule. Cron is 5-field (minute hour dom month
// dow); TZ is an IANA name ("" = UTC).
type RoutineSchedule struct {
	Cron string `json:"cron"`
	TZ   string `json:"tz,omitempty"`
}

// Routine is one bot's scheduled job.
type Routine struct {
	ID          string
	UserID      string
	BotID       string
	Name        string
	Instruction string
	Schedules   []RoutineSchedule // never nil when read from a store
	Enabled     bool
	// AlwaysReport turns the quiet option off: the run is told to post a result
	// every time. The zero value keeps the original behaviour (a run may answer
	// quiet), so existing rows and callers that never set it are unchanged.
	AlwaysReport bool
	CreatedBy    string // RoutineByUser | RoutineByBot
	// CreatedTaskID is the task whose agent created the routine (bot-made only).
	CreatedTaskID string
	// ThreadID is the hidden ThreadKindRoutine thread holding the run
	// transcripts ("" until the first run creates it).
	ThreadID string
	// NextRunAt is the next scheduled run (unix ms); 0 = not scheduled (disabled
	// or no schedule). The ticker claims due rows by compare-and-set on it.
	NextRunAt int64
	LastRunAt int64 // unix ms of the newest run start, 0 = never
	// LegacyNodeID / LegacyJobID record the node cron job this routine was
	// moved from ("Move to routine"), "" otherwise.
	LegacyNodeID string
	LegacyJobID  string
	CreatedAt    int64 // unix ms
	UpdatedAt    int64 // unix ms
}

// RoutinePatch updates the non-nil fields.
type RoutinePatch struct {
	Name         *string
	Instruction  *string
	Schedules    *[]RoutineSchedule
	Enabled      *bool
	AlwaysReport *bool
	ThreadID     *string
	NextRunAt    *int64
	LastRunAt    *int64
}

// RoutineRun is one run (or skip) of a routine.
type RoutineRun struct {
	ID        string
	RoutineID string
	UserID    string
	BotID     string
	Kind      string // RunKindScheduled | RunKindTest | RunKindTrigger
	TriggerID string // RunKindTrigger only
	EventID   string // the TriggerEvent that fired it (RunKindTrigger only)
	TaskID    string // "" for a skip
	State     string // RunStateRunning | RunStateDone
	Outcome   string // "" while running; Outcome* when done
	Summary   string // result text, or the skip/failure reason (<= MaxRoutineRunSummary)
	// Quiet is set by the agent (synus-routine quiet) before the run ends; the
	// finish then records OutcomeQuiet instead of posting.
	Quiet        bool
	ScheduledFor int64 // unix ms the run was due (0 for test/trigger)
	StartedAt    int64 // unix ms
	FinishedAt   int64 // unix ms, 0 while running
}

// Trigger fires a routine on an external event (webhook).
type Trigger struct {
	ID        string
	UserID    string
	RoutineID string
	Kind      string // TriggerWebhook
	Name      string
	// TokenHash is the hex SHA-256 of the URL token (POST /hooks/{token}); the
	// token itself is shown once at creation and never stored.
	TokenHash string
	TokenHint string // last 4 characters of the token, for display
	// Secret is the optional HMAC-SHA256 key for X-Synus-Signature /
	// X-Hub-Signature-256 ("" = no signature check). Stores keep it as given;
	// httpapi seals it before storing when a sealer is configured.
	Secret      string
	Enabled     bool
	PerHour     int   // accepted events per rolling hour; <= 0 = DefaultTriggerPerHour
	LastFiredAt int64 // unix ms, 0 = never
	CreatedAt   int64
	UpdatedAt   int64
}

// TriggerPatch updates the non-nil fields.
type TriggerPatch struct {
	Name        *string
	Secret      *string
	Enabled     *bool
	PerHour     *int
	LastFiredAt *int64
}

// TriggerEvent is one delivery to a trigger (kept for dedupe and the log).
type TriggerEvent struct {
	ID        string
	TriggerID string
	UserID    string
	// DedupeKey identifies a delivery (X-Synus-Delivery / X-GitHub-Delivery /
	// Idempotency-Key header, else the hex SHA-256 of the body). Unique per
	// trigger among stored events.
	DedupeKey  string
	Status     string // Trigger* status
	RunID      string // the RoutineRun it fired ("" unless accepted)
	Payload    string // the body, clipped to MaxTriggerPayload (accepted only)
	ReceivedAt int64  // unix ms
}

// BotUsageDay is one bot's hub-metered model use on one UTC day.
type BotUsageDay struct {
	Day       string `json:"day"` // "2006-01-02"
	Requests  int64  `json:"requests"`
	TokensIn  int64  `json:"tokens_in"`
	TokensOut int64  `json:"tokens_out"`
}

// RoutineStore persists routines, their runs, triggers and trigger events.
type RoutineStore interface {
	// CreateRoutine fills ID (when empty), CreatedAt/UpdatedAt, CreatedBy
	// (RoutineByUser when empty) and a non-nil Schedules. Fields are clipped to
	// the caps above.
	CreateRoutine(ctx context.Context, r Routine) (Routine, error)
	GetRoutine(ctx context.Context, userID, routineID string) (Routine, error) // ErrNotFound
	// ListRoutines returns the user's routines (botID "" = every bot), oldest first.
	ListRoutines(ctx context.Context, userID, botID string) ([]Routine, error)
	// UpdateRoutine applies p and sets UpdatedAt. ErrNotFound if absent.
	UpdateRoutine(ctx context.Context, userID, routineID string, p RoutinePatch) (Routine, error)
	// DeleteRoutine removes the routine with its runs, triggers and trigger
	// events (the hidden thread is left to the caller). ErrNotFound if absent.
	DeleteRoutine(ctx context.Context, userID, routineID string) error
	// DueRoutines lists enabled routines with 0 < next_run_at <= nowMs across
	// all users, oldest due first.
	DueRoutines(ctx context.Context, nowMs int64, limit int) ([]Routine, error)
	// ClaimRoutine moves an enabled routine's next_run_at from seenNext to
	// newNext and nothing else (compare-and-set). ok=false when the row is
	// disabled, gone, or another writer changed next_run_at first: the caller
	// must then leave it alone (several hub processes share the table).
	ClaimRoutine(ctx context.Context, userID, routineID string, seenNext, newNext int64) (bool, error)

	// CreateRoutineRun fills ID (when empty) and StartedAt (when 0). State
	// defaults to RunStateRunning, or RunStateDone when Outcome is set.
	CreateRoutineRun(ctx context.Context, run RoutineRun) (RoutineRun, error)
	GetRoutineRun(ctx context.Context, userID, runID string) (RoutineRun, error) // ErrNotFound
	// RoutineRunByTask finds the run of a task. ErrNotFound if none.
	RoutineRunByTask(ctx context.Context, userID, taskID string) (RoutineRun, error)
	// SetRoutineRunTask records the run's task id (the task is created after the run).
	SetRoutineRunTask(ctx context.Context, userID, runID, taskID string) error
	// MarkRoutineRunQuiet sets Quiet (and Summary when reason != "") on a
	// running run. No-op (nil) when the run is already done. ErrNotFound if absent.
	MarkRoutineRunQuiet(ctx context.Context, userID, runID, reason string) error
	// FinishRoutineRun moves a running run to RunStateDone with outcome and
	// summary (compare-and-set on the state). ok=false when it was already done
	// (another hub process finished it): the caller must not post again.
	FinishRoutineRun(ctx context.Context, userID, runID, outcome, summary string, atMs int64) (bool, error)
	// ListRoutineRuns returns a routine's runs, newest first, at most limit (<= 0 = 50).
	ListRoutineRuns(ctx context.Context, userID, routineID string, limit int) ([]RoutineRun, error)
	// OpenRoutineRuns lists running runs across all users started before
	// beforeMs (the reconcile pass), oldest first.
	OpenRoutineRuns(ctx context.Context, beforeMs int64, limit int) ([]RoutineRun, error)

	// CreateTrigger fills ID, timestamps, Enabled is taken as given. TokenHash
	// must be unique across all users.
	CreateTrigger(ctx context.Context, t Trigger) (Trigger, error)
	GetTrigger(ctx context.Context, userID, triggerID string) (Trigger, error) // ErrNotFound
	// TriggerByTokenHash looks a trigger up across users (POST /hooks/{token}). ErrNotFound.
	TriggerByTokenHash(ctx context.Context, tokenHash string) (Trigger, error)
	ListTriggers(ctx context.Context, userID, routineID string) ([]Trigger, error)
	UpdateTrigger(ctx context.Context, userID, triggerID string, p TriggerPatch) (Trigger, error)
	DeleteTrigger(ctx context.Context, userID, triggerID string) error // also its events
	// RecordTriggerEvent stores e (ID filled when empty). For Status
	// TriggerAccepted the (TriggerID, DedupeKey) pair must be new: inserted=false
	// (and nothing stored) when an accepted event with the same key exists.
	// Other statuses are always stored.
	RecordTriggerEvent(ctx context.Context, e TriggerEvent) (TriggerEvent, bool, error)
	// SetTriggerEventRun records the run an accepted event fired.
	SetTriggerEventRun(ctx context.Context, userID, eventID, runID string) error
	// CountTriggerEvents counts the trigger's accepted events received at or after sinceMs.
	CountTriggerEvents(ctx context.Context, triggerID string, sinceMs int64) (int, error)
	// ListTriggerEvents returns the trigger's events, newest first, at most limit (<= 0 = 50).
	ListTriggerEvents(ctx context.Context, userID, triggerID string, limit int) ([]TriggerEvent, error)
	// GetTriggerEvent returns one event (its payload feeds the run). ErrNotFound.
	GetTriggerEvent(ctx context.Context, userID, eventID string) (TriggerEvent, error)
}

// BotUsageStore is the per-bot cost meter over llm_usage_daily (bot_id column,
// migration 028). Callers type-assert.
type BotUsageStore interface {
	// AddBotLLMUsage adds requests and tokens to the (user, bot, day) row
	// (botID "" = not attributed) and returns the user's request total for the
	// day across all bots (the hub LLM proxy's daily budget). It replaces
	// LLMUsageStore.IncrLLMUsage, which keeps working as botID "".
	AddBotLLMUsage(ctx context.Context, userID, botID, day string, requests, tokensIn, tokensOut int64) (int64, error)
	// BotUsage returns the bot's rows for fromDay <= day <= toDay, oldest first.
	BotUsage(ctx context.Context, userID, botID, fromDay, toDay string) ([]BotUsageDay, error)
}

// Routine system lines (Message.Meta). A system line is a Message with Role
// "system", AuthorKind AuthorSystem, a readable Content and Meta JSON. The one
// discriminator for every system line (bot messaging too, see SystemLine in
// botmsg.go) is the "line" key. Routine lines also carry the same value in the
// legacy "type" key: rows stored before the unification have only "type", and
// readers accept either.
const (
	// LineRoutineCreated: {"line","type","routine_id","routine_name","bot_id","created_by","enabled"}.
	// The web shows a "Created routine" line plus an Enable choice card while
	// the routine is still disabled.
	LineRoutineCreated = "routine_created"
	// LineRoutineRan: {"line","type","routine_id","routine_name","bot_id","run_id","run_kind","outcome"},
	// posted right before the bot message carrying the result ("from routine").
	LineRoutineRan = "routine_ran"

	// Deprecated names of the same values.
	SystemMetaRoutineCreated = LineRoutineCreated
	SystemMetaRoutineRan     = LineRoutineRan
)

// RoutineLineMeta stamps meta with the shared discriminator ("line", plus the
// legacy "type") for a routine system line and returns it.
func RoutineLineMeta(line string, meta map[string]any) map[string]any {
	if meta == nil {
		meta = map[string]any{}
	}
	meta["line"] = line
	meta["type"] = line
	return meta
}

// MaxMessageMeta caps Message.Meta (bytes).
const MaxMessageMeta = 4096
