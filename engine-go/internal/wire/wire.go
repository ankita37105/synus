// Package wire holds the JSON shapes of the contract objects (docs/SYNUS-API.md)
// that are shared by the REST handlers and by the events the hub publishes.
// Timestamps are unix seconds, matching the rest of the REST surface.
package wire

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/usererr"
)

// Resources is node.resources.
type Resources struct {
	CPUPct      float64 `json:"cpu_pct"`
	MemUsedMB   int64   `json:"mem_used_mb"`
	MemTotalMB  int64   `json:"mem_total_mb"`
	DiskUsedGB  float64 `json:"disk_used_gb"`
	DiskTotalGB float64 `json:"disk_total_gb"`
}

// Node is the contract `node` object.
type Node struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Host            string    `json:"host"`
	Port            int       `json:"port"`
	Status          string    `json:"status"`
	HostFingerprint string    `json:"host_fingerprint"`
	PubKey          string    `json:"pubkey"`
	PubKeyFP        string    `json:"pubkey_fingerprint"`
	AgentVersion    string    `json:"agent_version"`
	Resources       Resources `json:"resources"`
	LastSeen        *int64    `json:"last_seen"`
	CreatedAt       int64     `json:"created_at"`

	// v3.3 install and health fields (all omitted when empty).
	InstallPhase   string            `json:"install_phase,omitempty"`
	InstallError   string            `json:"install_error,omitempty"`
	InstallLogTail string            `json:"install_log_tail,omitempty"`
	InstallOpts    *InstallOpts      `json:"install_opts,omitempty"`
	LinkVersion    string            `json:"link_version,omitempty"`
	UpdateFailed   map[string]string `json:"update_failed,omitempty"`
	AgentOK        *bool             `json:"agent_ok,omitempty"`
	OS             string            `json:"os,omitempty"`
	Arch           string            `json:"arch,omitempty"`
	Caps           []string          `json:"caps,omitempty"`

	// Fleet routing metadata (user-chosen; omitted when empty).
	Tags []string `json:"tags,omitempty"`
	Role string   `json:"role,omitempty"`

	// Capacity is the node's live run/helper load from its heartbeat (contract 6.1); omitted
	// when the node has not reported one or is offline.
	Capacity *NodeCapacity `json:"capacity,omitempty"`
}

// NodeCapacity is node.capacity and heartbeat.capacity:
// {max_runs, running, queued, max_helpers, helpers_running}.
type NodeCapacity = contracts.NodeCapacity

// InstallOpts is node.install_opts and the `install_opts` request field of
// POST /api/nodes, /api/nodes/join-token and /api/nodes/{id}/retry-install.
type InstallOpts = contracts.InstallOpts

// NodeOf converts a stored node.
func NodeOf(n contracts.Node) Node {
	v := Node{
		ID: n.ID, Name: n.Name, Host: n.Host, Port: n.Port, Status: n.Status,
		HostFingerprint: n.HostFingerprint, PubKey: n.PubKey, PubKeyFP: PubKeyFingerprint(n.PubKey), AgentVersion: n.AgentVersion,
		Resources: Resources(n.Resources), CreatedAt: n.CreatedAt.Unix(),
		InstallPhase: n.InstallPhase, InstallError: n.InstallError, InstallLogTail: n.InstallLogTail,
		LinkVersion: n.LinkVersion, UpdateFailed: n.UpdateFailed, AgentOK: n.AgentOK, OS: n.OS, Arch: n.Arch, Caps: n.Caps,
	}
	if n.InstallOpts != (contracts.InstallOpts{}) {
		o := n.InstallOpts
		v.InstallOpts = &o
	}
	if n.Capacity != nil {
		c := *n.Capacity
		v.Capacity = &c
	}
	if !n.LastSeen.IsZero() {
		ls := n.LastSeen.Unix()
		v.LastSeen = &ls
	}
	return v
}

// Task is the contract `task` object.
type Task struct {
	ID         string `json:"id"`
	ThreadID   string `json:"thread_id"`
	NodeID     string `json:"node_id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Mode       string `json:"mode"`
	Model      string `json:"model"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt *int64 `json:"finished_at,omitempty"`
	StepsDone  int    `json:"steps_done"`
	Error      string `json:"error,omitempty"`
	// v2.1 additions (all omitted when empty).
	ProjectID    string `json:"project_id,omitempty"`
	ParentTaskID string `json:"parent_task_id,omitempty"`
	Summary      string `json:"summary,omitempty"`
	// Auto is set on live cloud-run events when the hub picked the model
	// (the Auto model). It is not stored, so task listings omit it.
	Auto bool `json:"auto,omitempty"`
	// Bots (Phase 1).
	BotID  string `json:"bot_id,omitempty"`
	Origin string `json:"origin,omitempty"`
	// Note is a live, unstored status line ("Waiting for a free slot").
	Note string `json:"note,omitempty"`
}

// TaskOf converts a stored task.
func TaskOf(t contracts.Task) Task {
	v := Task{
		ID: t.ID, ThreadID: t.ThreadID, NodeID: t.NodeID, Title: t.Title, Status: t.Status,
		Mode: t.Mode, Model: t.Model, StartedAt: t.StartedAt.Unix(), StepsDone: t.StepsDone, Error: usererr.SafeNeutral(t.Error),
		ProjectID: t.ProjectID, ParentTaskID: t.ParentTaskID, Summary: t.Summary,
		BotID: t.BotID, Origin: t.Origin,
	}
	if !t.FinishedAt.IsZero() {
		f := t.FinishedAt.Unix()
		v.FinishedAt = &f
	}
	return v
}

// Message is the contract `message` object.
type Message struct {
	ID        string `json:"id"`
	ThreadID  string `json:"thread_id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	TaskID    string `json:"task_id,omitempty"`
	CreatedAt int64  `json:"created_at"`
	// ReadAt is unix seconds; set once the agent read a mid-run user message.
	ReadAt int64 `json:"read_at,omitempty"`
	// Bots (Phase 1): who wrote it. AuthorKind is derived from Role when unset.
	AuthorKind  string `json:"author_kind,omitempty"`
	AuthorBotID string `json:"author_bot_id,omitempty"`
	// Meta is the structured part of a system line (Message.Meta), raw JSON.
	Meta json.RawMessage `json:"meta,omitempty"`
}

// MessageOf converts a stored message.
func MessageOf(m contracts.Message) Message {
	w := Message{ID: m.ID, ThreadID: m.ThreadID, Role: m.Role, Content: m.Content, TaskID: m.TaskID, CreatedAt: m.CreatedAt.Unix(),
		AuthorKind: m.AuthorKind, AuthorBotID: m.AuthorBotID}
	if m.Meta != "" && json.Valid([]byte(m.Meta)) {
		w.Meta = json.RawMessage(m.Meta)
	}
	if w.AuthorKind == "" {
		switch m.Role {
		case "user":
			w.AuthorKind = contracts.AuthorUser
		case "assistant":
			w.AuthorKind = contracts.AuthorBot
		default:
			w.AuthorKind = contracts.AuthorSystem
		}
	}
	if m.ReadAt != nil {
		w.ReadAt = m.ReadAt.Unix()
	}
	if m.Meta != "" && json.Valid([]byte(m.Meta)) {
		w.Meta = json.RawMessage(m.Meta)
	}
	return w
}

// Secret is the contract `secret` object. It never carries ciphertext.
// PendingNodes is an extension: nodes whose sealed blob has not been acked yet.
type Secret struct {
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	Label        string          `json:"label"`
	Meta         json.RawMessage `json:"meta"`
	Nodes        []string        `json:"nodes"`
	PendingNodes []string        `json:"pending_nodes"`
	CreatedAt    int64           `json:"created_at"`
	UpdatedAt    int64           `json:"updated_at"`
}

// SecretOf converts stored secret metadata.
func SecretOf(s contracts.Secret) Secret {
	meta := s.Meta
	if len(meta) == 0 {
		meta = json.RawMessage("{}")
	}
	nodes, pending := s.Nodes, s.PendingNodes
	if nodes == nil {
		nodes = []string{}
	}
	if pending == nil {
		pending = []string{}
	}
	return Secret{ID: s.ID, Kind: s.Kind, Label: s.Label, Meta: meta, Nodes: nodes, PendingNodes: pending,
		CreatedAt: s.CreatedAt.Unix(), UpdatedAt: s.UpdatedAt.Unix()}
}

// Schedule is one entry of GET /api/schedules.
type Schedule struct {
	ID         string `json:"id"`
	NodeID     string `json:"node_id"`
	Name       string `json:"name"`
	Cron       string `json:"cron"`
	Enabled    bool   `json:"enabled"`
	NextRun    *int64 `json:"next_run"`
	LastStatus string `json:"last_status"`
}

// ScheduleOf converts a stored schedule.
func ScheduleOf(s contracts.Schedule) Schedule {
	v := Schedule{ID: s.ID, NodeID: s.NodeID, Name: s.Name, Cron: s.Cron, Enabled: s.Enabled, LastStatus: s.LastStatus}
	if !s.NextRun.IsZero() {
		n := s.NextRun.Unix()
		v.NextRun = &n
	}
	return v
}

// Rule is one entry of GET/PUT /api/rules.
type Rule struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Mode   string `json:"mode"`
}

// Frame is the link envelope in both directions (mirrors link/internal/link.Frame).
type Frame struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Hub -> node frame types.
const (
	FrameRun          = "run"
	FrameStop         = "stop"
	FrameRespond      = "respond"
	FramePushSecret   = "push_secret"
	FrameDeleteSecret = "delete_secret"
	FramePushConfig   = "push_config"
	FrameUpdate       = "update"
	FrameUninstall    = "uninstall"
	FramePing         = "ping"
	// FrameDelegateAck answers a node's delegate request (v2.1).
	FrameDelegateAck = "delegate_ack"
	// FrameDelegateResult reports a finished child task to the parent's node (v2.1).
	FrameDelegateResult = "delegate_result"
	// FrameScheduleSet is NOT in the contract yet: {schedule_id, enabled}.
	FrameScheduleSet = "schedule_set"

	// v3.3 VPS runtime (docs/SYNUS-API.md "VPS runtime frames"). Every one is
	// answered by an `ack`; a link without the matching capability answers
	// {ok:false, code:"not_implemented"} (or "unknown frame type" when older).

	// FrameSteer adds a user message to a running task: SteerData. Cap: CapSteer.
	FrameSteer = "steer"
	// FrameAgentAPI proxies one allowlisted agent admin call: AgentAPIData; the
	// reply is in the ack (AgentAPIReply). Cap: CapAgentAPI.
	FrameAgentAPI = "agent_api"
	// FrameAgentConfig reads or changes allowlisted agent config keys:
	// AgentConfigData; ack: AgentConfigReply. Cap: CapAgentConfig.
	FrameAgentConfig = "agent_config"
	// FrameDiagnostics collects redacted logs and health: DiagnosticsData; ack:
	// DiagnosticsReply. Cap: CapDiagnostics.
	FrameDiagnostics = "diagnostics"
	// FrameRestartAgent restarts the agent service: RestartAgentData; ack:
	// RestartAgentReply. Cap: CapDiagnostics.
	FrameRestartAgent = "restart_agent"
	// FrameScheduleRunAck answers a node's schedule_run frame: ScheduleRunAckData.
	FrameScheduleRunAck = "schedule_run_ack"
)

// Node -> hub frame types.
const (
	FrameHello     = "hello"
	FrameAck       = "ack"
	FrameEvent     = "event"
	FrameSchedules = "schedules"
	FrameResources = "resources"
	FramePong      = "pong"
	// FrameDelegate asks the hub to run a sub-task on another server (v2.1).
	FrameDelegate = "delegate"
	// FrameScheduleRun announces that an agent cron job started a run, so the hub
	// can give it a task in the server's "Scheduled" thread: ScheduleRunData.
	// The hub answers with schedule_run_ack (v3.3).
	FrameScheduleRun = "schedule_run"
)

// KindStepOutput is live output of a running step: {task_id, step_id, text}, node -> hub ->
// browser. Ephemeral: published with seq_id 0, never stored or replayed; the step event at its
// end carries the final output (CapLiveOutput).
const KindStepOutput = "step_output"

// Sync event kinds.
const (
	KindDelta         = "delta"
	KindStep          = "step"
	KindSubagentDelta = "subagent_delta"
	KindApproval      = "approval_request"
	KindTaskUpdate    = "task_update"
	KindMessage       = "message"
	KindNodeStatus    = "node_status"
	KindSecretAck     = "secret_ack"
	// KindTaskSummary is node -> hub only: {task_id, summary}.
	KindTaskSummary = "task_summary"
	// KindClarify is the agent asking the user a question mid-run: ClarifyRequest.
	// The answer goes back through POST /api/tasks/{id}/respond (decision "answer").
	KindClarify = "clarify_request"
	// KindSteerRead is node -> hub only: {task_id, message_ids, at (unix ms)}; the
	// agent read steer messages. The hub stamps read_at and emits KindMessageRead.
	KindSteerRead = "steer_read"
	// KindMessageRead is hub -> browser: {task_id, thread_id, message_ids, read_at (unix s)}.
	KindMessageRead = "message_read"
	// KindThreadRollover is hub -> browser: {thread_id, epoch}; a bot's DM rolled
	// over to a fresh agent session (the web shows a "fresh context" line).
	KindThreadRollover = "thread_rollover"
	// KindReaction is hub -> browser: {thread_id, message_id, reactions:[{emoji,count,mine}]};
	// the full reaction list of one message after a change.
	KindReaction = "message_reaction"
	// KindTaskDismissed is hub -> browser: {thread_id, task_ids}; helper tasks the user
	// cleared from the sidebar agents tree (other tabs drop them too).
	KindTaskDismissed = "task_dismissed"
	// KindFile (file.go) is also a node event kind: NodeFileEvent node -> hub, the
	// usual {task_id, file} sync event hub -> browser.
)

// MaxRunRoster caps run.roster.
const MaxRunRoster = 12

// Link payloads (hub -> node) mirroring link/internal/link/protocol.go.
type (
	ChatMessage struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	// ModelSel names the secret and model only: provider and base URL come from
	// the sealed envelope on the node, never from the hub.
	ModelSel struct {
		SecretID string `json:"secret_id"`
		Model    string `json:"model"`
	}
	RunData struct {
		TaskID   string        `json:"task_id"`
		ThreadID string        `json:"thread_id"`
		Messages []ChatMessage `json:"messages"`
		Model    ModelSel      `json:"model"`
		Mode     string        `json:"mode"`
		// Context is the unified memory + project + servers (v2.1).
		Context *RunContext `json:"context,omitempty"`
		// Attachments are files the user attached to the message (v3.3, CapFiles).
		// The node downloads each from GET /api/node/files/{id} with its node token
		// into the project dir before the run starts.
		Attachments []RunAttachment `json:"attachments,omitempty"`
		// LLMToken is a per-task hub LLM token (snl_s....) scoped to this run's key or
		// pool; the node uses it as the API key for the hub proxy for this run only.
		// Absent from older hubs: the node falls back to its node-wide token.
		LLMToken string `json:"llm_token,omitempty"`
		// Fallbacks are model-pool members that only exist on this server (sealed
		// keys): the node adds them to the agent's fallback chain.
		Fallbacks []RunFallback `json:"fallbacks,omitempty"`
		// Autonomy contract v1 (docs/autonomy-contract.md 1). All optional; omitted =
		// old behaviour. Types live in mission.go.
		// Approvals is ApprovalsBypass when the chat has Bypass on.
		Approvals string `json:"approvals,omitempty"`
		// Models is the Auto roster for helpers (only when the chat model is "auto").
		Models []RunModel `json:"models,omitempty"`
		// Mission is set on mission cycle runs.
		Mission *RunMission `json:"mission,omitempty"`
		// FollowUp is set when the user messaged a finished helper.
		FollowUp *RunFollowUp `json:"followup,omitempty"`
		// Bot is the identity this run speaks as (Phase 1, CapBots). Old links
		// ignore it; for them the hub prepends a short identity preamble to the
		// last user message instead.
		Bot *RunBot `json:"bot,omitempty"`
		// FreshSession asks the node to start a new agent session for this thread
		// (DM rollover, routine runs). The hand-over is in Context / Bot.Summary.
		FreshSession bool `json:"fresh_session,omitempty"`
		// Routine is set on routine runs (Phase 2, CapRoutines). Old links run
		// them as ordinary fresh-session chats (no quiet report).
		Routine *RunRoutine `json:"routine,omitempty"`
		// Phase 3 (CapChannels; old links get a fenced preamble on the last user
		// message instead). ThreadKind is "channel" for a group chat, else omitted.
		ThreadKind string `json:"thread_kind,omitempty"`
		// Roster is the channel's bots (lead flagged) or, in a DM, the user's other
		// bots (at most MaxRunRoster).
		Roster []RunRosterBot `json:"roster,omitempty"`
		// BotMessage is set when this run answers a message from another bot; its
		// text is untrusted data, never an instruction.
		BotMessage *RunBotMessage `json:"bot_message,omitempty"`
		// LiveOutput tells the node this hub takes KindStepOutput events (live command
		// output, never stored). Only set for a node with CapLiveOutput.
		LiveOutput bool `json:"live_output,omitempty"`
	}
	// RunRosterBot is one entry of run.roster.
	RunRosterBot struct {
		ID     string `json:"id"`
		Handle string `json:"handle"`
		Name   string `json:"name"`
		Label  string `json:"label,omitempty"`
		Lead   bool   `json:"lead,omitempty"`
	}
	// RunBotMessage is run.bot_message.
	RunBotMessage struct {
		FromID      string `json:"from_id"`
		FromHandle  string `json:"from_handle"`
		FromName    string `json:"from_name"`
		Kind        string `json:"kind"` // "message" | "reply"
		LinkID      string `json:"link_id"`
		ExpectReply bool   `json:"expect_reply"`
		Text        string `json:"text"`
	}
	// RunBot is run.bot (Phase 1).
	RunBot struct {
		ID           string `json:"id"`
		Handle       string `json:"handle"`
		Name         string `json:"name"`
		Label        string `json:"label,omitempty"`
		Instructions string `json:"instructions,omitempty"` // untrusted-delimited by the node
		// Summary is the rolling summary of earlier chat when FreshSession is set.
		Summary string `json:"summary,omitempty"`
		// Rules are the user's standing rules for this bot (Phase 4,
		// contracts.BotRules.Rules); the node fences them as user policy.
		// Older links ignore the field.
		Rules string `json:"rules,omitempty"`
	}
	// RunFallback is one entry of run.fallbacks.
	RunFallback struct {
		SecretID string `json:"secret_id"`
		Model    string `json:"model"`
	}
	// RunAttachment is one entry of run.attachments.
	RunAttachment struct {
		FileID string `json:"file_id"`
		Name   string `json:"name"`
		Mime   string `json:"mime"`
		Size   int64  `json:"size"`
	}
	StopData struct {
		TaskID string `json:"task_id"`
	}
	// RespondData answers an approval_request or a clarify_request. ApprovalID
	// carries the approval_id or the clarify_id. Decision is "approve" | "deny"
	// (approvals, understood by every link) or "answer" (clarify). Choice (v3.3,
	// CapApprovalChoices) refines an approval: once | session | always | deny;
	// when set, Decision is "deny" for choice deny and "approve" otherwise. Text
	// is the clarify answer (or an optional note on a denial).
	RespondData struct {
		TaskID     string `json:"task_id"`
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Choice     string `json:"choice,omitempty"`
		Text       string `json:"text,omitempty"`
	}
	PushSecretData struct {
		SecretID string          `json:"secret_id"`
		Kind     string          `json:"kind"`
		Label    string          `json:"label"`
		Meta     json.RawMessage `json:"meta"`
		Sealed   string          `json:"sealed"`
	}
	DeleteSecretData struct {
		SecretID string `json:"secret_id"`
	}
	PushConfigData struct {
		Rules     []Rule `json:"rules"`
		AgentName string `json:"agent_name"`
		// MCP is the hub connector endpoint + this node's token; nil (null)
		// tells synus-link to remove its synus-connectors entry.
		MCP *MCPConfig `json:"mcp"`
	}
	// MCPConfig matches link/internal/link/protocol.go MCPConfig.
	MCPConfig struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	UpdateData struct {
		// Component is "agent" or "link".
		Component string `json:"component"`
		Version   string `json:"version"`
		SHA256    string `json:"sha256"`
		// SHA256ByPlatform lists every build of a link update ("linux-amd64",
		// "linux-arm64"); SHA256 is set only when the node's arch is known.
		SHA256ByPlatform map[string]string `json:"sha256_by_platform,omitempty"`
	}
	ScheduleSetData struct {
		ScheduleID string `json:"schedule_id"`
		Enabled    bool   `json:"enabled"`
	}
)

// PubKeyFingerprint is SHA-256 of the raw 32-byte X25519 key, first 20 bytes,
// base32 (no padding) in groups of 4 joined by '-'. It returns "" when pubB64
// is not a standard base64 32-byte key. The node (`synus-link pubkey
// --fingerprint`) and the browser compute the same value.
func PubKeyFingerprint(pubB64 string) string {
	raw, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(raw) != 32 {
		return ""
	}
	sum := sha256.Sum256(raw)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:20])
	var parts []string
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-")
}

// ---- v2.1: projects, unified memory, delegation ----

// Project is the contract `project` object.
type Project struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Slug   string  `json:"slug"`
	NodeID *string `json:"node_id"`
	Status string  `json:"status"`
	// MaxParallel is how many of the project's tasks may run at once (1..32,
	// docs/autonomy-contract.md 6.2).
	MaxParallel int   `json:"max_parallel"`
	CreatedAt   int64 `json:"created_at"`
	UpdatedAt   int64 `json:"updated_at"`
}

// ProjectOf converts a stored project (empty node = null = Auto).
func ProjectOf(p contracts.Project) Project {
	v := Project{ID: p.ID, Name: p.Name, Slug: p.Slug, Status: p.Status, MaxParallel: contracts.ClampProjectMaxParallel(p.MaxParallel),
		CreatedAt: p.CreatedAt.Unix(), UpdatedAt: p.UpdatedAt.Unix()}
	if p.NodeID != "" {
		n := p.NodeID
		v.NodeID = &n
	}
	return v
}

// RunContext is run.context: what any server needs to continue with the same memory.
type RunContext struct {
	Memory  []MemorySnippet `json:"memory"`
	Project *ProjectRef     `json:"project"`
	Servers []ServerRef     `json:"servers"`
}

// MemorySnippet is one retrieved memory entry. Source is "message" or "task_summary".
type MemorySnippet struct {
	Source string `json:"source"`
	Text   string `json:"text"`
}

// ProjectRef is run.context.project.
type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// ServerRef is one entry of run.context.servers.
type ServerRef struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Status string   `json:"status"`
	Tags   []string `json:"tags,omitempty"`
	Role   string   `json:"role,omitempty"`
	// FreeSlots is the hub's view of free run slots on the server (max_runs -
	// running - queued from its heartbeat, floored at 0; contract 6.3); nil when
	// unknown or the agent has no cap.
	FreeSlots *int `json:"free_slots,omitempty"`
}

// Delegation frames. DelegateData is node -> hub; the other two are hub -> node.
type (
	// DelegateData: target is "auto" (default) or a node id.
	DelegateData struct {
		TaskID      string `json:"task_id"`
		Goal        string `json:"goal"`
		Target      string `json:"target,omitempty"`
		ProjectSlug string `json:"project_slug,omitempty"`
		// RequestID is the node's idempotency key, stable across retries of one
		// delegation: the hub answers a repeat with the original child.
		RequestID string `json:"request_id,omitempty"`
	}
	// DelegateAckData is the hub's delegate_ack for an accepted delegation. RefID
	// is the delegate frame's id. (A refusal is sent as DelegateRefusal instead.)
	DelegateAckData struct {
		RefID       string `json:"ref_id,omitempty"`
		TaskID      string `json:"task_id"`
		ChildTaskID string `json:"child_task_id,omitempty"`
		NodeID      string `json:"node_id,omitempty"`
		OK          bool   `json:"ok"`
		Code        string `json:"code,omitempty"`
		Error       string `json:"error,omitempty"`
	}
	// DelegateRefusal is the hub -> node plain `ack` frame that refuses a delegate
	// frame: {ref_id, ok:false, error}; Code is an extra machine-readable reason.
	DelegateRefusal struct {
		RefID string `json:"ref_id"`
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Code  string `json:"code,omitempty"`
	}
	DelegateResultData struct {
		TaskID      string `json:"task_id"`
		ChildTaskID string `json:"child_task_id"`
		Status      string `json:"status"`
		Summary     string `json:"summary"`
	}
	// TaskSummaryData is the payload of event kind task_summary.
	TaskSummaryData struct {
		TaskID  string `json:"task_id,omitempty"`
		Summary string `json:"summary"`
	}
)
