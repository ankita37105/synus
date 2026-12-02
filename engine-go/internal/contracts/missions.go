package contracts

import "context"

// Mission states (docs/autonomy-contract.md 4.1).
const (
	MissionActive  = "active"
	MissionPaused  = "paused"
	MissionBlocked = "blocked"
	MissionDone    = "done"
)

// DefaultMissionDailyCap is the cycles-per-UTC-day cap when none is set.
const DefaultMissionDailyCap = 200

// MaxPlanSteps caps Mission.Plan.
const MaxPlanSteps = 12

// Plan step states.
const (
	StepPending = "pending"
	StepRunning = "running"
	StepDone    = "done"
	StepBlocked = "blocked"
)

// PlanStep is one line of a mission plan.
type PlanStep struct {
	Title string `json:"title"`
	State string `json:"state"` // pending | running | done | blocked
	Note  string `json:"note,omitempty"`
}

// Mission is a thread's "keep working" loop. One per (user, thread).
type Mission struct {
	ThreadID    string   `json:"thread_id"`
	UserID      string   `json:"-"`
	NodeID      string   `json:"-"`
	Goal        string   `json:"goal"`
	State       string   `json:"state"` // MissionActive | MissionPaused | MissionBlocked | MissionDone
	Cycle       int      `json:"cycle"`
	CyclesToday int      `json:"cycles_today"`
	Day         string   `json:"-"` // "2006-01-02" UTC; a new day resets CyclesToday
	DailyCap    int      `json:"daily_cap"`
	NextWakeAt  int64    `json:"next_wake_at"` // unix ms, 0 = not scheduled
	Idle        int      `json:"idle"`         // consecutive cycles with nothing new
	LastReport  string   `json:"last_report"`
	Needs       []string `json:"needs"` // never nil when read from a store
	// Plan is the agent's short step list for the mission (<= MaxPlanSteps); never nil.
	Plan []PlanStep `json:"plan"`
	// Auto: the chat was started on the Auto model, so every cycle re-picks the
	// model and sends the helpers' roster (contract 4.3).
	Auto      bool  `json:"-"`
	CreatedAt int64 `json:"-"` // unix ms
	UpdatedAt int64 `json:"updated_at"`
}

// EventQuery selects part of a user's sync log (ThreadEvents).
type EventQuery struct {
	ThreadID string   // "" = every thread
	SinceSeq int64    // seq_id > SinceSeq
	Kinds    []string // empty = every kind
	// Limit caps the rows (<= 0 means 1000). With more matches the NEWEST are
	// kept; the result is always in seq order.
	Limit int
}

// ThreadSettings are per-chat switches. The zero value is the default.
type ThreadSettings struct {
	ThreadID  string `json:"-"`
	UserID    string `json:"-"`
	Bypass    bool   `json:"bypass"`
	UpdatedAt int64  `json:"-"` // unix ms
}

// MissionStore persists missions, per-thread settings and per-thread "seen"
// marks. Part of Store.
type MissionStore interface {
	// GetMission returns ErrNotFound when the thread has no mission.
	GetMission(ctx context.Context, userID, threadID string) (Mission, error)
	// PutMission upserts by (UserID, ThreadID). CreatedAt is kept from the
	// first insert; UpdatedAt is set to now when zero; DailyCap <= 0 becomes
	// DefaultMissionDailyCap.
	PutMission(ctx context.Context, m Mission) error
	// PutMissionIf is PutMission with optimistic concurrency: an existing row is
	// only overwritten while its updated_at is still seenUpdatedAt (0 = the
	// caller expects no row). ok=false when another writer changed it first;
	// the caller then reloads and re-applies its change.
	PutMissionIf(ctx context.Context, m Mission, seenUpdatedAt int64) (bool, error)
	// DueMissions lists active missions with 0 < next_wake_at <= nowMs, oldest wake first.
	DueMissions(ctx context.Context, nowMs int64, limit int) ([]Mission, error)
	// ClaimMission moves an active mission's next_wake_at from seenWake to
	// newWake and nothing else (compare-and-set). ok=false when the row is not
	// active any more or another writer changed next_wake_at first: the caller
	// must then leave the mission alone (several hub processes share the table).
	ClaimMission(ctx context.Context, userID, threadID string, seenWake, newWake int64) (bool, error)

	// ThreadEvents is a bounded, filtered EventsSince (digest and unread counts).
	ThreadEvents(ctx context.Context, userID string, q EventQuery) ([]SyncEvent, error)

	// GetThreadSettings returns the zero value (with ids filled) when none saved.
	GetThreadSettings(ctx context.Context, userID, threadID string) (ThreadSettings, error)
	PutThreadSettings(ctx context.Context, s ThreadSettings) error

	// SetThreadSeen records the last seen sync seq; it only ever moves forward.
	SetThreadSeen(ctx context.Context, userID, threadID string, seq int64) error
	// ThreadSeen returns thread id -> last seen seq for the user.
	ThreadSeen(ctx context.Context, userID string) (map[string]int64, error)
}
