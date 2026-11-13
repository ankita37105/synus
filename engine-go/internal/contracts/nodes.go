package contracts

import (
	"context"
	"encoding/json"
	"time"
)

// This file holds the node / secret / task / schedule / rules persistence
// contracts. The SQLite store (internal/store) implements them today; a
// Postgres implementation will follow. Every method is scoped by userID where
// the row has an owner, and must return ErrNotFound (never another user's row)
// for ids owned by someone else.

// ---- Nodes ----

// Node statuses (docs/SYNUS-API.md "Nodes").
const (
	NodeStatusPendingHostConfirm = "pending_host_confirm"
	NodeStatusInstalling         = "installing"
	NodeStatusOnline             = "online"
	NodeStatusOffline            = "offline"
	NodeStatusError              = "error"
	NodeStatusUpdating           = "updating"
)

// NodeResources is the last resource sample reported by the node.
type NodeResources struct {
	CPUPct      float64
	MemUsedMB   int64
	MemTotalMB  int64
	DiskUsedGB  float64
	DiskTotalGB float64
}

// Node is a user VPS running synus-link. Token hashes are never part of Node.
type Node struct {
	ID              string
	UserID          string
	Name            string
	Host            string
	Port            int
	Status          string
	HostFingerprint string // "SHA256:..." of the pinned SSH host key ("" for join-token nodes)
	PubKey          string // base64 X25519 public key that secrets are sealed to
	AgentVersion    string
	Resources       NodeResources
	LastSeen        time.Time // zero = never connected
	CreatedAt       time.Time

	// Install and health state (v3.3, see docs/SYNUS-API.md "VPS runtime").
	InstallPhase   string            // last reported installer phase ("" = none)
	InstallError   string            // machine code + short reason of the last failed install ("" = none)
	InstallLogTail string            // redacted tail of the installer output (<= MaxInstallLogTail bytes)
	InstallAt      time.Time         // last install activity (start, retry or report); zero = never
	InstallOpts    InstallOpts       // options the install was started with
	LinkVersion    string            // synus-link version from hello
	UpdateFailed   map[string]string // component ("agent"|"link") -> version that failed on this node
	AgentOK        *bool             // agent health from hello/resources; nil = not reported (older link)
	OS             string            // e.g. "ubuntu 24.04" (installer report)
	Arch           string            // "amd64" | "arm64"
	Caps           []string          // link capabilities from hello (see wire.Cap*)
}

// MaxInstallLogTail bounds Node.InstallLogTail (the stores keep the last bytes).
const MaxInstallLogTail = 16 << 10

// InstallOpts are the whitelisted installer options a user can pick in the panel.
// Apt and root-level work goes through the approval-gated broker; there is no
// full-sudo option.
type InstallOpts struct {
	AllowApt    bool `json:"allow_apt,omitempty"`    // the broker may install apt packages (each needs an approval)
	WithDocker  bool `json:"with_docker,omitempty"`  // install Docker
	WithBrowser bool `json:"with_browser,omitempty"` // install the Chromium system libraries for the browser tool
	NoSwap      bool `json:"no_swap,omitempty"`      // skip the automatic 2 GB swapfile on hosts with < 2 GB RAM
	// NoDelegations makes this server refuse tasks that another of the user's servers hands it
	// (G43: lateral movement). The zero value accepts them, so existing nodes keep working; it is
	// stored with the other options (the install_opts JSON), so it needs no schema change.
	NoDelegations bool `json:"no_delegations,omitempty"`
}

// InstallReport is one installer progress/failure report (POST /api/node/install-report).
// Empty fields leave the stored value unchanged.
type InstallReport struct {
	Phase   string
	Failed  bool   // the install stopped; Error says why
	Error   string // "<code>: <message>" (redacted by the caller)
	LogTail string // redacted, capped tail
	OS      string
	Arch    string
}

// NodePatch updates the non-nil fields of a node.
type NodePatch struct {
	Name            *string
	Host            *string
	Port            *int
	Status          *string
	HostFingerprint *string
	AgentVersion    *string
	Resources       *NodeResources
	LastSeen        *time.Time

	InstallPhase   *string
	InstallError   *string
	InstallLogTail *string
	InstallAt      *time.Time
	InstallOpts    *InstallOpts
	LinkVersion    *string
	UpdateFailed   *map[string]string
	AgentOK        *bool
	OS             *string
	Arch           *string
	Caps           *[]string
}

// NodeRegistration is what a node presents when it redeems a join token.
type NodeRegistration struct {
	NodeTokenHash string // hex sha256 of the node token (the token itself is never stored)
	PubKey        string
	AgentVersion  string
	Hostname      string
}

// NodeStore persists nodes and their credentials (hashes only).
type NodeStore interface {
	// CreateNode inserts n (n.ID is honoured when set, else generated).
	CreateNode(ctx context.Context, n Node) (Node, error)
	// GetNode returns the user's node; ErrNotFound if absent or owned by another user.
	GetNode(ctx context.Context, userID, nodeID string) (Node, error)
	ListNodes(ctx context.Context, userID string) ([]Node, error)
	// UpdateNode applies the patch; ErrNotFound if absent.
	UpdateNode(ctx context.Context, userID, nodeID string, p NodePatch) (Node, error)
	// DeleteNode removes the node, its tokens and its per-node secret state.
	DeleteNode(ctx context.Context, userID, nodeID string) error
	// CreateJoinToken stores the hash of a single-use join token for the node.
	CreateJoinToken(ctx context.Context, userID, nodeID, tokenHash string, expiresAt time.Time) error
	// RedeemJoinToken atomically consumes a valid join token (ErrTokenInvalid
	// otherwise), records the registration (pubkey, token hash, version; Host is
	// set to Hostname when empty) and returns the node.
	RedeemJoinToken(ctx context.Context, joinTokenHash string, now time.Time, reg NodeRegistration) (Node, error)
	// JoinTokenValid reports whether the join token exists, is unused and unexpired
	// (it is NOT consumed; used to authorise the installer's bundle download).
	JoinTokenValid(ctx context.Context, joinTokenHash string, now time.Time) (bool, error)
	// NodeByTokenHash authenticates a node daemon; ErrNotFound if unknown.
	NodeByTokenHash(ctx context.Context, tokenHash string) (Node, error)
	// HasRegisteredNode reports whether the user has any node that ever registered.
	HasRegisteredNode(ctx context.Context, userID string) (bool, error)
	// MarkAllNodesOffline resets nodes left "online"/"updating" by a previous
	// process (called once at startup).
	MarkAllNodesOffline(ctx context.Context) error
	// MarkStaleInstalls sets status "error" (and install_error = code when empty)
	// on nodes still "installing" or "pending_host_confirm" whose last install
	// activity (InstallAt, else CreatedAt) is before `before`. Platform-wide
	// housekeeping; returns the changed nodes.
	MarkStaleInstalls(ctx context.Context, before time.Time, code string) ([]Node, error)
	// SetInstallReport records an installer report and bumps InstallAt. A report
	// with Failed set moves an "installing"/"pending_host_confirm" node to "error".
	SetInstallReport(ctx context.Context, userID, nodeID string, r InstallReport) (Node, error)
}

// ---- Secrets ----

// Secret is metadata only; the hub never holds plaintext.
type Secret struct {
	ID           string
	UserID       string
	Kind         string // "model" | "env"
	Label        string
	Meta         json.RawMessage // non-secret JSON object
	Nodes        []string        // nodes that acknowledged the secret
	PendingNodes []string        // nodes whose sealed blob is still waiting for an ack
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// PendingSecret is a sealed blob waiting to be acked by a node.
type PendingSecret struct {
	Secret Secret
	Sealed string // base64 crypto_box_seal ciphertext
}

// SecretStore keeps secret metadata and, per node, the sealed ciphertext only
// until the node acknowledges it (then the ciphertext is deleted).
type SecretStore interface {
	// CreateSecret stores metadata plus one sealed blob per node id. s.ID is the
	// browser-generated id and must be set; ErrConflict if ANY user already has it.
	// Meta is display-only: nodes trust only the sealed envelope.
	CreateSecret(ctx context.Context, s Secret, sealed map[string]string) (Secret, error)
	GetSecret(ctx context.Context, userID, secretID string) (Secret, error)
	ListSecrets(ctx context.Context, userID string) ([]Secret, error)
	// UpdateSecret changes label/meta (nil = keep) and replaces the sealed blob
	// for each node in sealed (marking it pending again).
	UpdateSecret(ctx context.Context, userID, secretID string, label *string, meta json.RawMessage, sealed map[string]string) (Secret, error)
	// DeleteSecret removes the secret, records a pending delete for every node that
	// had or was waiting for it, and returns those node ids.
	DeleteSecret(ctx context.Context, userID, secretID string) (nodeIDs []string, err error)
	// PendingDeletes lists secret ids whose delete_secret the node has not acked yet.
	PendingDeletes(ctx context.Context, nodeID string) ([]string, error)
	// AckDelete clears one pending delete.
	AckDelete(ctx context.Context, nodeID, secretID string) error
	// PendingSecrets lists blobs for nodeID not yet acked, oldest first.
	PendingSecrets(ctx context.Context, nodeID string) ([]PendingSecret, error)
	// AckSecret records the node's answer and ALWAYS deletes the ciphertext. On
	// ok the node is recorded as holding the secret; otherwise the error text is
	// kept and the blob is not retried. ErrNotFound if there is no such pending row.
	AckSecret(ctx context.Context, userID, nodeID, secretID string, ok bool, errMsg string) error
	// HasAckedModel reports whether any model secret was acked by >=1 node.
	HasAckedModel(ctx context.Context, userID string) (bool, error)
	// ModelSecretOnNode reports whether secretID (a model secret of the user) is acked on nodeID.
	ModelSecretOnNode(ctx context.Context, userID, secretID, nodeID string) (bool, error)
	// FirstModelSecretOnNode returns the oldest acked model secret on nodeID; ErrNotFound if none.
	FirstModelSecretOnNode(ctx context.Context, userID, nodeID string) (Secret, error)
}

// ---- Tasks ----

// Task statuses.
const (
	TaskQueued  = "queued"
	TaskRunning = "running"
	TaskWaiting = "waiting"
	TaskDone    = "done"
	TaskFailed  = "failed"
	TaskStopped = "stopped"
)

// TaskTerminal reports whether status is final.
func TaskTerminal(status string) bool {
	return status == TaskDone || status == TaskFailed || status == TaskStopped
}

// ValidTransition is the task state machine: queued -> running|waiting|terminal,
// running <-> waiting, running|waiting -> terminal; terminal states are final.
// Same-state updates are allowed (idempotent).
func ValidTransition(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case TaskQueued:
		return to == TaskRunning || to == TaskWaiting || TaskTerminal(to)
	case TaskRunning:
		return to == TaskWaiting || TaskTerminal(to)
	case TaskWaiting:
		return to == TaskRunning || TaskTerminal(to)
	}
	return false
}

// Task is one agent run.
type Task struct {
	ID         string
	UserID     string
	ThreadID   string
	NodeID     string
	Title      string
	Status     string
	Mode       string
	Model      string
	StartedAt  time.Time
	FinishedAt time.Time // zero = not finished
	StepsDone  int
	Error      string

	// v2.1 (projects & multi-server).
	ProjectID     string // "" = quick chat, not locked
	ParentTaskID  string // "" = top-level task; else the delegating parent
	ModelSecretID string // model key chosen at creation (queued tasks start later)
	Prompt        string // delegated child tasks: the goal; chat tasks read the thread
	Summary       string // node-reported task summary (<= 2 KB)
}

// TaskPatch updates the non-nil fields. A Status change is validated against
// ValidTransition by the store (ErrInvalidTransition).
type TaskPatch struct {
	Status     *string
	StepsDone  *int
	Error      *string
	FinishedAt *time.Time
	Model      *string
	// IfStatus, when set, makes the update conditional: it applies only while
	// the task still has this status, else the store returns
	// ErrInvalidTransition without changing anything (compare-and-set).
	IfStatus *string
}

// TaskStore persists agent runs.
type TaskStore interface {
	CreateTask(ctx context.Context, t Task) (Task, error)
	GetTask(ctx context.Context, userID, taskID string) (Task, error)
	// ListTasks returns newest first; status "" = all.
	ListTasks(ctx context.Context, userID, status string) ([]Task, error)
	UpdateTask(ctx context.Context, userID, taskID string, p TaskPatch) (Task, error)
	// SetTaskSummary stores the node-reported summary, also for finished tasks.
	SetTaskSummary(ctx context.Context, userID, taskID, summary string) (Task, error)
	// ClaimNextProjectTask atomically starts the oldest queued task of the project
	// (queued -> running) when no other task of the project is running or waiting.
	// ok=false: nothing was claimed (project busy or no queued task).
	ClaimNextProjectTask(ctx context.Context, userID, projectID string) (t Task, ok bool, err error)
	// ActiveProjectTask returns the running/waiting task holding the project lock.
	ActiveProjectTask(ctx context.Context, userID, projectID string) (t Task, ok bool, err error)
	// ListProjectTasks returns the project's tasks oldest first; status "" = all.
	ListProjectTasks(ctx context.Context, userID, projectID, status string) ([]Task, error)
	// ListChildTasks returns the tasks delegated by parentID, oldest first.
	ListChildTasks(ctx context.Context, userID, parentID string) ([]Task, error)
	// ListActiveChildTasks returns the parent's non-terminal children (no
	// 500-row cap), oldest first.
	ListActiveChildTasks(ctx context.Context, userID, parentID string) ([]Task, error)
	// RunningTasksByNode counts, per node, the tasks that currently load it
	// (running, waiting, or dispatched quick-chat tasks not yet reported).
	RunningTasksByNode(ctx context.Context, userID string) (map[string]int, error)
	// ClearTaskProject detaches the project from its tasks (after a project delete).
	ClearTaskProject(ctx context.Context, userID, projectID string) error
}

// ---- Projects ----

// Project statuses.
const (
	ProjectActive   = "active"
	ProjectArchived = "archived"
)

// Project groups chats and tasks that live on one server at a time. NodeID ""
// means "Auto": the hub pins a server when the first task starts. Slug is
// immutable (the files live in ~/synus/projects/<slug>/ on the server).
type Project struct {
	ID        string
	UserID    string
	Name      string
	Slug      string
	NodeID    string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProjectPatch updates the non-nil fields. NodeID "" unpins (back to Auto).
type ProjectPatch struct {
	Name   *string
	NodeID *string
	Status *string
}

// ProjectStore persists projects.
type ProjectStore interface {
	// CreateProject inserts p; ErrConflict when the user already has that slug.
	CreateProject(ctx context.Context, p Project) (Project, error)
	GetProject(ctx context.Context, userID, projectID string) (Project, error)
	GetProjectBySlug(ctx context.Context, userID, slug string) (Project, error)
	// ListProjects returns the user's projects, newest first.
	ListProjects(ctx context.Context, userID string) ([]Project, error)
	// UpdateProject applies the patch. Changing the pinned node while a task of
	// the project is running or waiting returns ErrProjectBusy.
	UpdateProject(ctx context.Context, userID, projectID string, p ProjectPatch) (Project, error)
	// PinProjectNode sets the node only if the project is still unpinned and
	// returns the current row either way (the loser of a race sees the winner).
	PinProjectNode(ctx context.Context, userID, projectID, nodeID string) (Project, error)
	// DeleteProject removes the project and detaches its threads and tasks.
	DeleteProject(ctx context.Context, userID, projectID string) error
}

// ---- Schedules (mirror of what nodes report) ----

// Schedule is a recurring agent job living on a node.
type Schedule struct {
	ID         string
	UserID     string
	NodeID     string
	Name       string
	Cron       string
	Enabled    bool
	NextRun    time.Time // zero = unknown
	LastStatus string
}

// ScheduleStore mirrors node-reported schedules.
type ScheduleStore interface {
	// ReplaceSchedules swaps the node's whole schedule list.
	ReplaceSchedules(ctx context.Context, userID, nodeID string, s []Schedule) error
	ListSchedules(ctx context.Context, userID string) ([]Schedule, error)
	GetSchedule(ctx context.Context, userID, scheduleID string) (Schedule, error)
	SetScheduleEnabled(ctx context.Context, userID, scheduleID string, enabled bool) error
}

// ---- Rules ----

// Rule is one permission rule ("action in plain language" + mode).
type Rule struct {
	ID     string
	Action string
	Mode   string // "auto" | "when_told" | "ask" | "hand_off"
}

// RulesStore persists the user's permission rules as one ordered list.
type RulesStore interface {
	GetRules(ctx context.Context, userID string) ([]Rule, error)
	SaveRules(ctx context.Context, userID string, rules []Rule) error
}

// HubSecretStore keeps envelope-encrypted blobs for hub-stored model keys
// (secret.meta.storage = "hub"). The store never sees plaintext; encryption is
// done by internal/hubkeys. It is separate from Store so existing fakes keep
// compiling; both real stores implement it. Blobs vanish with their secret.
type HubSecretStore interface {
	// PutHubSecret upserts the blob for one of userID's secrets (ErrNotFound otherwise).
	PutHubSecret(ctx context.Context, userID, secretID string, blob []byte) error
	// GetHubSecret returns the blob; ErrNotFound if the user has no such blob.
	GetHubSecret(ctx context.Context, userID, secretID string) ([]byte, error)
}
