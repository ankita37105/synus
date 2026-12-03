// Package link implements the websocket protocol between synus-link and the hub
// (docs/SYNUS-API.md, "Node daemon") and the handlers behind each frame type.
package link

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"runtime"

	"github.com/synus/link/internal/vault"
)

// Frame is the envelope in both directions.
type Frame struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// NewID returns a random 128-bit hex id (UUID-shaped enough for correlation).
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Frame types, hub to node.
const (
	TypeRun          = "run"
	TypeStop         = "stop"
	TypeRespond      = "respond"
	TypePushSecret   = "push_secret"
	TypeDeleteSecret = "delete_secret"
	TypePushConfig   = "push_config"
	TypeUpdate       = "update"
	TypeUninstall    = "uninstall"
	TypePing         = "ping"
	// TypeScheduleSet pauses or resumes one agent cron job: {schedule_id, enabled}.
	TypeScheduleSet = "schedule_set"
	// TypeDelegateAck / TypeDelegateResult answer a node's delegate frame (v2.1).
	TypeDelegateAck    = "delegate_ack"
	TypeDelegateResult = "delegate_result"

	// v3.3 VPS runtime (docs/SYNUS-API.md "VPS runtime frames"); each is acked.
	TypeSteer        = "steer"         // SteerData -> steer.go
	TypeAgentAPI     = "agent_api"     // AgentAPIData, reply in the ack -> admin.go
	TypeAgentConfig  = "agent_config"  // AgentConfigData -> admin.go
	TypeDiagnostics  = "diagnostics"   // DiagnosticsData -> diag.go
	TypeRestartAgent = "restart_agent" // RestartAgentData -> diag.go
	// TypeScheduleRunAck answers our schedule_run frame -> schedules.go.
	TypeScheduleRunAck = "schedule_run_ack"
)

// Frame types, node to hub.
const (
	TypeHello     = "hello"
	TypeAck       = "ack"
	TypeEvent     = "event"
	TypeSchedules = "schedules"
	TypeResources = "resources"
	TypePong      = "pong"
	// TypeDelegate hands a sub-task to another server through the hub (v2.1).
	TypeDelegate = "delegate"
	// TypeScheduleRun announces a cron job run so the hub gives it a task (v3.3).
	TypeScheduleRun = "schedule_run"
)

// Event kinds (same as the browser sync stream).
const (
	KindDelta         = "delta"
	KindStep          = "step"
	KindSubagentDelta = "subagent_delta"
	KindApproval      = "approval_request"
	KindTaskUpdate    = "task_update"
	KindMessage       = "message"
	// KindTaskSummary carries the <= 2 KB summary the hub stores as memory.
	KindTaskSummary = "task_summary"
	// KindClarify is the agent asking the user a question: ClarifyRequest (v3.3).
	KindClarify = "clarify_request"
	// KindSteerRead tells the hub the agent read mid-run user messages (steer):
	// {task_id, message_ids, at (unix ms)}.
	KindSteerRead = "steer_read"
	// KindFile names a file uploaded to POST /api/node/files: FileEvent (v3.3).
	KindFile = "file"
)

// ChatMessage is one entry of run.messages.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ModelSel is run.model.
type ModelSel struct {
	SecretID string `json:"secret_id"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url,omitempty"`
}

// RunData is the payload of a run frame.
type RunData struct {
	TaskID   string        `json:"task_id"`
	ThreadID string        `json:"thread_id"`
	Messages []ChatMessage `json:"messages"`
	Model    ModelSel      `json:"model"`
	Mode     string        `json:"mode"`
	// Context is the unified memory, project and server list the hub attaches (v2.1).
	Context *RunContext `json:"context,omitempty"`
	// Attachments are files attached to the user's message (v3.3, CapFiles):
	// download each from GET /api/node/files/{id} into the project dir.
	Attachments []RunAttachment `json:"attachments,omitempty"`
	// LLMToken is a per-task hub LLM token scoped to this run's key or pool (hubllm.go).
	// Empty from older hubs: the node-wide token is used.
	LLMToken string `json:"llm_token,omitempty"`
	// Fallbacks are model-pool members that live only on this server (sealed keys).
	Fallbacks []RunFallback `json:"fallbacks,omitempty"`

	// Autonomy contract v1 (docs/autonomy-contract.md section 1); all optional.
	// Approvals "bypass" = auto-approve everything except deny globs and catastrophic commands.
	Approvals string `json:"approvals,omitempty"`
	// Models is the Auto roster helpers may pick from (chat model "auto" only).
	Models []RunModel `json:"models,omitempty"`
	// Mission is set on mission cycles.
	Mission *RunMission `json:"mission,omitempty"`
	// FollowUp is set when the user messaged a finished helper.
	FollowUp *RunFollowUp `json:"followup,omitempty"`

	// Phase 1 bots (CapBots). Bot is the identity this run speaks as (runcontext.go adds it at
	// the top of the run instructions); nil = the server's default agent, as before.
	Bot *RunBot `json:"bot,omitempty"`
	// FreshSession starts a new agent session for this thread (DM rollover, routine runs): no
	// history is sent; the hand-over is in Context and Bot.Summary (cyclesession.go).
	FreshSession bool `json:"fresh_session,omitempty"`

	// Routine is set on runs a routine started (Phase 2, CapRoutines; routine.go).
	Routine *RunRoutine `json:"routine,omitempty"`

	// routineKey is set by the link (routine.go): the --task value a routine run passes to
	// synus-routine (the hub's report key when it is a safe file name, else task id + nonce).
	routineKey string
	// Phase 3 bot messaging (CapChannels; docs/specs/PHASE3-BOT-MESSAGING.md section 5).
	// ThreadKind is "channel" for a channel thread (several bots in one thread), "" otherwise: a
	// channel run keeps its own agent session per bot (cyclesession.go runSessionKey).
	ThreadKind string `json:"thread_kind,omitempty"`
	// Roster lists the bots of this channel, or on a DM run the user's other bots (<= 12).
	Roster []RunRosterBot `json:"roster,omitempty"`
	// BotMessage is set when this run answers a message another of the user's bots sent
	// (message_bot); its text is untrusted and fenced (runcontext.go).
	BotMessage *RunBotMessage `json:"bot_message,omitempty"`
	// LiveOutput: the hub takes ephemeral step_output events (CapLiveOutput; liveout.go). An
	// older hub never sets it, so the link never sends it a kind it does not know.
	LiveOutput bool `json:"live_output,omitempty"`

	// reportKey is set by the link (never sent by the hub): the --task value a mission cycle
	// passes to synus-mission, the task id plus a per-run nonce (mission.go).
	reportKey string
}

// ApprovalsBypass is the run.approvals value of a chat with Bypass permissions on.
const ApprovalsBypass = "bypass"

// KindMissionReport is the node -> hub event a mission cycle ends with: MissionReport.
const KindMissionReport = "mission_report"

// RunModel is one entry of run.models (Auto roster).
type RunModel struct {
	SecretID string `json:"secret_id"`
	Model    string `json:"model"`
	Tier     string `json:"tier"`  // "strong" | "fast" | "cheap"
	Label    string `json:"label"` // human name
}

// RunMission is run.mission.
type RunMission struct {
	Goal       string `json:"goal"`
	Cycle      int    `json:"cycle"`       // 1-based
	LastReport string `json:"last_report"` // <= 4000 chars
	Tracker    string `json:"tracker"`     // relative to the project dir, default "TRACKER.md"
	// FreshSession: a hub-scheduled cycle; it runs in a new agent session seeded only with the
	// mission block (cyclesession.go). Unset on a user-message mission turn.
	FreshSession bool `json:"fresh_session,omitempty"`
	// Notes is the hub's summary of the mission's team notes board (untrusted, <= 3000 chars).
	Notes string `json:"notes,omitempty"`
}

// RunBot is run.bot (Phase 1). Instructions and Summary are user/hub text: the node fences them.
type RunBot struct {
	ID           string `json:"id"`
	Handle       string `json:"handle"`
	Name         string `json:"name"`
	Label        string `json:"label,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	// Summary is the rolling summary of earlier chat when FreshSession is set.
	Summary string `json:"summary,omitempty"`
	// Rules are the user's standing rules for this bot (Phase 4): fenced as user policy.
	Rules string `json:"rules,omitempty"`
}

// ThreadKindChannel is run.thread_kind of a channel thread.
const ThreadKindChannel = "channel"

// RunRosterBot is one entry of run.roster (Phase 3).
type RunRosterBot struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`
	Lead   bool   `json:"lead,omitempty"`
}

// RunBotMessage is run.bot_message (Phase 3): the message from another bot this run answers.
type RunBotMessage struct {
	FromID      string `json:"from_id"`
	FromHandle  string `json:"from_handle"`
	FromName    string `json:"from_name"`
	Kind        string `json:"kind"` // "message" | "reply"
	LinkID      string `json:"link_id"`
	ExpectReply bool   `json:"expect_reply"`
	Text        string `json:"text"`
}

// RunFollowUp is run.followup.
type RunFollowUp struct {
	AgentID string   `json:"agent_id"`
	Name    string   `json:"name"`
	Goal    string   `json:"goal"`
	Summary string   `json:"summary"`
	Files   []string `json:"files"`
}

// MissionReport is the payload of a mission_report event (also the file synus-mission writes).
type MissionReport struct {
	TaskID string   `json:"task_id"`
	Kind   string   `json:"kind"` // report | block | done
	Text   string   `json:"text"`
	Needs  []string `json:"needs,omitempty"`
}

// RunFallback is one entry of run.fallbacks.
type RunFallback struct {
	SecretID string `json:"secret_id"`
	Model    string `json:"model"`
}

// RunAttachment is one entry of run.attachments.
type RunAttachment struct {
	FileID string `json:"file_id"`
	Name   string `json:"name"`
	Mime   string `json:"mime"`
	Size   int64  `json:"size"`
}

// RunContext is run.context.
type RunContext struct {
	Memory  []MemorySnippet `json:"memory"`
	Project *ProjectRef     `json:"project"`
	Servers []ServerRef     `json:"servers"`
}

// MemorySnippet is one relevant memory excerpt.
type MemorySnippet struct {
	Source string `json:"source"`
	Text   string `json:"text"`
}

// ProjectRef names the project a run belongs to.
type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// ServerRef is one of the user's servers.
type ServerRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// Tags and Role are the user's routing labels (fleet); empty on old hubs.
	Tags []string `json:"tags,omitempty"`
	Role string   `json:"role,omitempty"`
	// FreeSlots is the hub's view of free run slots on the server (contract 6.3); nil = unknown.
	FreeSlots *int `json:"free_slots,omitempty"`
}

// StopData is the payload of a stop frame.
type StopData struct {
	TaskID string `json:"task_id"`
}

// RespondData is the payload of a respond frame. ApprovalID is the approval_id
// or the clarify_id. Decision: approve | deny | answer (clarify). Choice (v3.3):
// once | session | always | deny refines an approval; Text is the clarify answer.
type RespondData struct {
	TaskID     string `json:"task_id"`
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"`
	Choice     string `json:"choice,omitempty"`
	Text       string `json:"text,omitempty"`
}

// PushSecretData is the payload of a push_secret frame.
type PushSecretData struct {
	SecretID string          `json:"secret_id"`
	Kind     string          `json:"kind"`
	Label    string          `json:"label"`
	Meta     json.RawMessage `json:"meta"`
	Sealed   string          `json:"sealed"`
}

// DeleteSecretData is the payload of a delete_secret frame.
type DeleteSecretData struct {
	SecretID string `json:"secret_id"`
}

// Rule is one permission rule.
type Rule struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Mode   string `json:"mode"`
}

// PushConfigData is the payload of a push_config frame.
// FallbackProvider is one entry of the agent's fallback_providers chain.
type FallbackProvider = vault.FallbackProvider

type PushConfigData struct {
	Rules     []Rule `json:"rules"`
	AgentName string `json:"agent_name"`
	// MCP is the hub connector endpoint for this node; nil (or null) removes the synus-connectors entry.
	MCP *MCPConfig `json:"mcp"`
	// Fallbacks is the managed agent fallback chain (sealed model-pool members): entries
	// {provider: "custom:synus-<hex id>", model}. Only the synus-managed part of
	// fallback_providers is replaced. With FallbacksOnly the push changes nothing else.
	Fallbacks     []FallbackProvider `json:"fallbacks,omitempty"`
	FallbacksOnly bool               `json:"fallbacks_only,omitempty"`
}

// UpdateData is the payload of an update frame.
type UpdateData struct {
	// Component is "agent" or "link"; empty means "agent" (older hubs).
	Component string `json:"component,omitempty"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	// SHA256ByPlatform lists every build of a link update ("linux-amd64", "linux-arm64"); when
	// SHA256 is empty (or differs) the node uses its own platform entry.
	SHA256ByPlatform map[string]string `json:"sha256_by_platform,omitempty"`
}

// ScheduleSetData is the payload of a schedule_set frame.
type ScheduleSetData struct {
	ScheduleID string `json:"schedule_id"`
	Enabled    bool   `json:"enabled"`
}

// platformKey is this binary's key in UpdateData.SHA256ByPlatform ("linux-amd64"); tests override it.
var platformKey = runtime.GOOS + "-" + runtime.GOARCH

// MCPConfig is the hub's connector MCP endpoint (Streamable HTTP) and this node's token.
type MCPConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// ---- v3.3 VPS runtime (mirrors engine-go/internal/wire/vps.go) ----

// ProtocolVersion is sent in hello.protocol (absent = 1).
const ProtocolVersion = 2

// Capabilities announced in hello.caps. Only list a capability once its
// feature is built: the hub sends v3.3 frames and fields only to nodes that
// announce them. Each later unit adds its own to linkCaps.
const (
	CapSteer           = "steer"
	CapFiles           = "files"
	CapClarify         = "clarify"
	CapApprovalChoices = "approval_choices"
	CapAgentAPI        = "agent_api"
	CapAgentConfig     = "agent_config"
	CapDiagnostics     = "diagnostics"
	CapScheduleRuns    = "schedule_runs"
	CapSessions        = "sessions"
	CapHubLLM          = "hub_llm"
	CapPrivileged      = "privileged"
	CapReattach        = "reattach"
	CapBots            = "bots"         // run.bot + run.fresh_session understood (Phase 1)
	CapRoutines        = "routines"     // run.routine understood, routine_report sent (Phase 2)
	CapChannels        = "channels"     // run.thread_kind, run.roster, run.bot_message understood (Phase 3)
	CapGatewayBots     = "gateway_bots" // agent_config synus.gateway_bots + platforms.slack.enabled (Phase 7)
	CapLiveOutput      = "live_output"  // run.live_output understood, step_output events sent (liveout.go)
)

// Ack codes (ack.code).
const (
	CodeNotImplemented = "not_implemented"
	CodeBusy           = "busy"
	CodeNotRunning     = "not_running"
	CodeNotAllowed     = "not_allowed"
)

// Respond decisions and approval choices.
const (
	DecisionApprove = "approve"
	DecisionDeny    = "deny"
	DecisionAnswer  = "answer"

	ChoiceOnce    = "once"
	ChoiceSession = "session"
	ChoiceAlways  = "always"
	ChoiceDeny    = "deny"
)

// Approval kinds (approval_request.kind).
const (
	ApprovalKindCommand    = "command"
	ApprovalKindPrivileged = "privileged" // root broker call: once/deny only
)

// ApprovalRequest is the approval_request event payload.
type ApprovalRequest struct {
	ApprovalID string            `json:"approval_id"`
	Summary    string            `json:"summary"`
	Command    string            `json:"command,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Choices    []string          `json:"choices,omitempty"`
	Privileged *PrivilegedAction `json:"privileged,omitempty"`
	Source     string            `json:"source,omitempty"` // "chat" | "schedule"
	ExpiresAt  int64             `json:"expires_at,omitempty"`
}

// PrivilegedAction is one root broker call shown on an approval card.
type PrivilegedAction struct {
	Verb   string   `json:"verb"`
	Args   []string `json:"args,omitempty"`
	Path   string   `json:"path,omitempty"`
	Detail string   `json:"detail,omitempty"`
	Size   int      `json:"size,omitempty"`   // byte length of the content (file.write, nginx.site)
	SHA256 string   `json:"sha256,omitempty"` // sha256 (hex) of the full content
}

// ClarifyRequest is the clarify_request event payload.
type ClarifyRequest struct {
	ClarifyID string   `json:"clarify_id"`
	Question  string   `json:"question"`
	Choices   []string `json:"choices,omitempty"`
	ExpiresAt int64    `json:"expires_at,omitempty"`
	// Optional login-form card (docs/specs/VAULT-LOGIN-REQUEST.md): form is only "vault_login".
	Form           string `json:"form,omitempty"`
	Origin         string `json:"origin,omitempty"`
	SuggestedLabel string `json:"suggested_label,omitempty"`
}

// FileEvent is the payload of a file event (the file was uploaded first).
type FileEvent struct {
	FileID string `json:"file_id"`
}

// SteerData is the payload of a steer frame.
type SteerData struct {
	TaskID    string `json:"task_id"`
	MessageID string `json:"message_id,omitempty"`
	Text      string `json:"text"`
}

// AgentAPIData is the payload of an agent_api frame; the reply rides in the ack
// as {status, body}.
type AgentAPIData struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Query  string          `json:"query,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// AgentConfigData is the payload of an agent_config frame (op get|set); the ack
// carries {values?, applied?, restart_pending?}.
type AgentConfigData struct {
	Op     string                     `json:"op"`
	Values map[string]json.RawMessage `json:"values,omitempty"`
}

// DiagnosticsData is the payload of a diagnostics frame; the ack carries
// {sections:{name:text}, truncated?, collected_at}.
type DiagnosticsData struct {
	Sections []string `json:"sections,omitempty"`
	Lines    int      `json:"lines,omitempty"`
}

// RestartAgentData is the payload of a restart_agent frame; the ack carries
// {restarted?, deferred?}.
type RestartAgentData struct {
	Force bool `json:"force,omitempty"`
}

// ScheduleRunData is the schedule_run frame (node -> hub).
type ScheduleRunData struct {
	RequestID  string `json:"request_id"`
	ScheduleID string `json:"schedule_id"`
	Name       string `json:"name,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	// OriginThread is the thread that created the job (autonomy contract v1); the hub may post there.
	OriginThread string `json:"origin_thread,omitempty"`
}

// ScheduleRunAckData is the schedule_run_ack frame (hub -> node).
type ScheduleRunAckData struct {
	RefID    string `json:"ref_id"`
	OK       bool   `json:"ok"`
	TaskID   string `json:"task_id,omitempty"`
	ThreadID string `json:"thread_id,omitempty"`
	Code     string `json:"code,omitempty"`
	Error    string `json:"error,omitempty"`
}

// AgentHealth is the agent part of hello.resources and the resources frame.
type AgentHealth struct {
	OK    *bool  `json:"agent_ok,omitempty"` // nil = unknown
	PID   int    `json:"agent_pid,omitempty"`
	Error string `json:"agent_error,omitempty"`
}

// errNotImplemented is the public ack error of a v3.3 frame whose feature is
// not built yet; the ack also carries code not_implemented.
var errNotImplemented = errors.New("not implemented on this node yet")

// ackNotImplemented answers f with ok:false, code not_implemented.
func (h *Handler) ackNotImplemented(f Frame) {
	h.ack(f, errNotImplemented, map[string]any{"code": CodeNotImplemented})
}
