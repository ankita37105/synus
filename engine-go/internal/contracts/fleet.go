package contracts

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Fleet (multi-server) contracts. Kept in their own file so the core Store
// interface and the existing fakes stay untouched: both real stores implement
// FleetStore, and callers type-assert it.

// Plan statuses.
const (
	PlanRunning = "running"
	PlanDone    = "done"
	PlanStopped = "stopped"
)

// MaxNodeTags and MaxTagChars bound a server's tags.
const (
	MaxNodeTags  = 12
	MaxTagChars  = 32
	MaxRoleChars = 32
)

// NodeFleet is the user-chosen routing metadata of one server.
type NodeFleet struct {
	Tags []string `json:"tags"`
	Role string   `json:"role"`
}

// LaneSpec is one lane of a plan as the agent asked for it.
type LaneSpec struct {
	Label     string   `json:"label"`
	Target    string   `json:"target"` // server name/id or "tag:<tag>"
	Goal      string   `json:"goal"`   // clipped for display
	Resources []string `json:"resources,omitempty"`
}

// Plan is one fan-out (run_on_servers / run_on_server) of a cloud chat.
type Plan struct {
	ID           string
	UserID       string
	ThreadID     string
	ParentTaskID string
	Status       string
	MaxParallel  int
	Lanes        []LaneSpec
	CreatedAt    time.Time
}

// PlanLane is a lane's latest attempt joined with its task (TaskID "" while the
// lane has not started: waiting for a free slot).
type PlanLane struct {
	PlanID    string `json:"plan_id"`
	Label     string `json:"label"`
	Target    string `json:"target"`
	TaskID    string `json:"task_id"`
	Attempt   int    `json:"attempt"`
	NodeID    string `json:"node_id"`
	Status    string `json:"status"` // task status, or "pending"
	StepsDone int    `json:"steps_done"`
	Error     string `json:"error,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Waiting   string `json:"waiting,omitempty"` // e.g. "waiting for site:shop.example (held by web-2)"
}

// Claim is an expiring exclusive lock on a named resource.
type Claim struct {
	UserID    string    `json:"-"`
	Resource  string    `json:"resource"`
	Holder    string    `json:"holder"` // "plan:<plan id>:<lane label>"
	Label     string    `json:"label"`  // lane label for display
	NodeID    string    `json:"node_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// FleetStore persists fleet metadata. Everything is scoped by userID.
type FleetStore interface {
	// GetNodeFleet returns the server's tags and role (zero value when none).
	GetNodeFleet(ctx context.Context, userID, nodeID string) (NodeFleet, error)
	// ListNodeFleet returns the metadata of every server that has any.
	ListNodeFleet(ctx context.Context, userID string) (map[string]NodeFleet, error)
	// SetNodeFleet replaces tags and role; ErrNotFound when the node is not the user's.
	SetNodeFleet(ctx context.Context, userID, nodeID string, f NodeFleet) error

	CreatePlan(ctx context.Context, p Plan) (Plan, error)
	GetPlan(ctx context.Context, userID, planID string) (Plan, error)
	// ListPlans returns the thread's plans, newest first (at most 20).
	ListPlans(ctx context.Context, userID, threadID string) ([]Plan, error)
	SetPlanStatus(ctx context.Context, userID, planID, status string) error
	// TagTask records which plan, lane and attempt a task belongs to.
	TagTask(ctx context.Context, userID, taskID, planID, label string, attempt int) error
	// GetTaskLane returns the plan, lane label and attempt a task was tagged with
	// (ErrNotFound when it is not a lane task).
	GetTaskLane(ctx context.Context, userID, taskID string) (planID, label string, attempt int, err error)
	// ListPlanLanes returns the plan's lanes (latest attempt each, in spec order).
	ListPlanLanes(ctx context.Context, userID, planID string) ([]PlanLane, error)

	// AcquireClaims takes every resource for holder in one step: all or none.
	// An expired claim or one already held by holder is taken over. When another
	// holder has one, nothing is taken and that claim is returned.
	AcquireClaims(ctx context.Context, userID, holder, label, nodeID string, resources []string, now, expires time.Time) (*Claim, error)
	// ExtendClaims pushes the expiry of everything holder holds (heartbeat).
	ExtendClaims(ctx context.Context, userID, holder string, expires time.Time) (int, error)
	ReleaseClaims(ctx context.Context, userID, holder string) (int, error)
	// SweepClaims deletes expired claims of every user.
	SweepClaims(ctx context.Context, now time.Time) (int, error)
	// ListClaims returns the user's live (unexpired) claims.
	ListClaims(ctx context.Context, userID string, now time.Time) ([]Claim, error)
}

// ---- what the cloud agent sees (orch.Fleet implements FleetAPI) ----

// FleetServer is one row of list_servers.
type FleetServer struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Tags        []string `json:"tags"`
	Role        string   `json:"role,omitempty"`
	Status      string   `json:"status"` // ready | busy | offline | installing | updating | agent_down | error | no_model_key
	Load        float64  `json:"load"`
	Running     int      `json:"running_tasks"`
	Caps        []string `json:"caps,omitempty"`
	PVault      bool     `json:"pvault"`
	Connectors  []string `json:"connectors,omitempty"`
	VaultLabels []string `json:"vault_labels,omitempty"`
	AcceptsWork bool     `json:"accepts_delegations"`
}

// FleetLaneIn asks for one lane.
type FleetLaneIn struct {
	Label     string   `json:"label,omitempty"`
	Server    string   `json:"server,omitempty"`
	Tag       string   `json:"tag,omitempty"`
	Goal      string   `json:"goal"`
	Resources []string `json:"resources,omitempty"`
}

// FleetLaneOut is a lane's state; Summary is at most 2 KB.
type FleetLaneOut struct {
	TaskID  string `json:"task_id,omitempty"`
	PlanID  string `json:"plan_id,omitempty"`
	Lane    string `json:"lane"`
	Server  string `json:"server,omitempty"`
	Status  string `json:"status"` // pending|queued|running|waiting|done|failed|stopped
	Attempt int    `json:"attempt"`
	Summary string `json:"summary,omitempty"`
	Error   string `json:"error,omitempty"`
	Note    string `json:"note,omitempty"`
}

// FleetAPI is what the hub's cloud agent calls for the fleet tools.
type FleetAPI interface {
	ListServers(ctx context.Context, userID string) ([]FleetServer, error)
	// Run starts the lanes (a single lane = run_on_server). With wait it blocks
	// until they finish (or the wait cap), else returns as soon as they are started.
	Run(ctx context.Context, parent Task, lanes []FleetLaneIn, maxParallel int, wait bool) (planID string, out []FleetLaneOut, err error)
	Collect(ctx context.Context, userID string, taskIDs []string, planID string, wait bool) ([]FleetLaneOut, error)
	Stop(ctx context.Context, userID, taskID string) (FleetLaneOut, error)
}

var fleetNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

// NormalizeNodeFleet lowercases and validates tags and role: tags are 1-32
// characters of a-z 0-9 _ . - (at most 12, duplicates dropped); the role is one
// such word or empty. The error text is meant for the user.
func NormalizeNodeFleet(f NodeFleet) (NodeFleet, error) {
	out := NodeFleet{Tags: []string{}}
	seen := map[string]bool{}
	for _, t := range f.Tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" {
			continue
		}
		if len(t) > MaxTagChars || !fleetNameRe.MatchString(t) {
			return NodeFleet{}, fmt.Errorf("tag %q must be 1-%d characters: letters, digits, dot, dash or underscore", t, MaxTagChars)
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		out.Tags = append(out.Tags, t)
	}
	if len(out.Tags) > MaxNodeTags {
		return NodeFleet{}, fmt.Errorf("at most %d tags per server", MaxNodeTags)
	}
	sort.Strings(out.Tags)
	role := strings.ToLower(strings.TrimSpace(f.Role))
	if role != "" && (len(role) > MaxRoleChars || !fleetNameRe.MatchString(role)) {
		return NodeFleet{}, fmt.Errorf("role must be one short word (letters, digits, dot, dash or underscore)")
	}
	out.Role = role
	return out, nil
}

// HasTag reports whether the server carries tag (the role counts as a tag).
func (f NodeFleet) HasTag(tag string) bool {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if tag == "" {
		return false
	}
	if f.Role == tag {
		return true
	}
	for _, t := range f.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

// MergeLanes joins a plan's lane specs with the tasks that ran them (tasks are
// ordered by attempt ascending; the last task of a label is its latest attempt).
// A spec lane without a task is "pending".
func MergeLanes(p Plan, tasks []PlanLane) []PlanLane {
	latest := map[string]PlanLane{}
	order := []string{}
	for _, t := range tasks {
		if _, ok := latest[t.Label]; !ok {
			order = append(order, t.Label)
		}
		latest[t.Label] = t
	}
	out := make([]PlanLane, 0, len(p.Lanes))
	used := map[string]bool{}
	for _, sp := range p.Lanes {
		l, ok := latest[sp.Label]
		if !ok {
			l = PlanLane{PlanID: p.ID, Label: sp.Label, Status: "pending"}
		}
		l.Target = sp.Target
		used[sp.Label] = true
		out = append(out, l)
	}
	for _, label := range order {
		if !used[label] {
			out = append(out, latest[label])
		}
	}
	return out
}
