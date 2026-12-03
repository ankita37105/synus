package wire

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// ---- v3.3: VPS runtime (docs/SYNUS-API.md "VPS runtime") ----

// ProtocolVersion is the link protocol this hub speaks. A hello without
// `protocol` is version 1 (links before v3.3).
const ProtocolVersion = 2

// Link capabilities announced in hello.caps. The hub only sends a v3.3 frame
// or field to a node whose hello lists the matching capability.
const (
	CapSteer           = "steer"            // steer frame
	CapFiles           = "files"            // run.attachments + file events
	CapClarify         = "clarify"          // clarify_request events, respond decision "answer"
	CapApprovalChoices = "approval_choices" // respond.choice once|session|always|deny
	CapAgentAPI        = "agent_api"        // agent_api frame
	CapAgentConfig     = "agent_config"     // agent_config frame
	CapDiagnostics     = "diagnostics"      // diagnostics + restart_agent frames
	CapScheduleRuns    = "schedule_runs"    // schedule_run frames (cron output to chat)
	CapSessions        = "sessions"         // one agent session per thread (only new input is sent)
	CapHubLLM          = "hub_llm"          // the node can use the hub LLM proxy (HubLLMProvider)
	CapPrivileged      = "privileged"       // the root broker is installed (privileged approvals)
	CapReattach        = "reattach"         // runs survive a link restart (hello.active_tasks is authoritative)
	CapBots            = "bots"             // run.bot + run.fresh_session understood (Phase 1)
	CapRoutines        = "routines"         // run.routine + routine_report events (synus-routine quiet, Phase 2)
	CapChannels        = "channels"         // run.thread_kind + run.roster + run.bot_message understood (Phase 3)
	CapGatewayBots     = "gateway_bots"     // agent_config synus.gateway_bots + platforms.slack.enabled understood (Phase 7)
	CapLiveOutput      = "live_output"      // run.live_output understood; the node sends step_output events
)

// HasCap reports whether caps contains c.
func HasCap(caps []string, c string) bool {
	for _, x := range caps {
		if x == c {
			return true
		}
	}
	return false
}

// HelloData is the node's hello frame (node -> hub). Fields after Resources are v3.3.
type HelloData struct {
	NodeID       string            `json:"node_id"`
	AgentVersion string            `json:"agent_version"`
	LinkVersion  string            `json:"link_version"`
	Arch         string            `json:"arch,omitempty"`
	UpdateFailed map[string]string `json:"update_failed,omitempty"`
	Resources    *ResourcesData    `json:"resources,omitempty"`
	// Protocol is the link's protocol version (absent = 1).
	Protocol int `json:"protocol,omitempty"`
	// Caps lists the link's capabilities (Cap*).
	Caps []string `json:"caps,omitempty"`
	// ActiveTasks are the hub task ids the link is still running. With
	// CapReattach the hub fails the node's running tasks that are not listed.
	ActiveTasks []string `json:"active_tasks,omitempty"`
}

// ResourcesData is the resources frame and hello.resources (node -> hub).
// The agent_* fields are v3.3; nil AgentOK means "not reported".
type ResourcesData struct {
	CPUPct      float64 `json:"cpu_pct"`
	MemUsedMB   int64   `json:"mem_used_mb"`
	MemTotalMB  int64   `json:"mem_total_mb"`
	DiskUsedGB  float64 `json:"disk_used_gb"`
	DiskTotalGB float64 `json:"disk_total_gb"`
	AgentOK     *bool   `json:"agent_ok,omitempty"`
	AgentPID    int     `json:"agent_pid,omitempty"`
	AgentError  string  `json:"agent_error,omitempty"` // short code: "agent_down", "agent_missing", ...
}

// Respond decisions and approval choices.
const (
	DecisionApprove = "approve"
	DecisionDeny    = "deny"
	DecisionAnswer  = "answer" // clarify reply

	ChoiceOnce    = "once"
	ChoiceSession = "session"
	ChoiceAlways  = "always"
	ChoiceDeny    = "deny"
)

// Approval kinds (approval_request.kind; absent = ApprovalKindCommand).
const (
	// ApprovalKindCommand is the agent's own dangerous-command approval.
	ApprovalKindCommand = "command"
	// ApprovalKindPrivileged is a root action through the node's privileged
	// broker (apt, systemctl on allowlisted units, nginx/certbot, ufw, files in
	// /etc/synus-managed). Every call needs its own approval: the only choices
	// are once and deny (the broker refuses session/always).
	ApprovalKindPrivileged = "privileged"
)

// ApprovalRequest is the approval_request event payload (node -> hub -> browser).
type ApprovalRequest struct {
	TaskID     string `json:"task_id"`
	ApprovalID string `json:"approval_id"`
	Summary    string `json:"summary"`
	Command    string `json:"command,omitempty"`
	// Kind is ApprovalKindCommand (default) or ApprovalKindPrivileged (v3.3).
	Kind string `json:"kind,omitempty"`
	// Choices are the buttons to offer (v3.3). Absent: approve/deny only.
	Choices []string `json:"choices,omitempty"`
	// Privileged describes the broker call when Kind is privileged.
	Privileged *PrivilegedAction `json:"privileged,omitempty"`
	// Source is "chat" (default) or "schedule" (a cron job queued it to chat).
	Source string `json:"source,omitempty"`
	// ExpiresAt is unix seconds after which the node treats it as denied (0 = no timeout).
	ExpiresAt int64 `json:"expires_at,omitempty"`
}

// PrivilegedAction is one root broker call shown on an approval card.
type PrivilegedAction struct {
	Verb   string   `json:"verb"`             // apt_install | systemctl | nginx | certbot | ufw | write_file
	Args   []string `json:"args,omitempty"`   // verb arguments, exactly as the broker will run them
	Path   string   `json:"path,omitempty"`   // write_file: target under /etc/synus-managed
	Detail string   `json:"detail,omitempty"` // human summary (diff preview for write_file, capped)
}

// ClarifyRequest is the clarify_request event payload.
type ClarifyRequest struct {
	TaskID    string   `json:"task_id"`
	ClarifyID string   `json:"clarify_id"`
	Question  string   `json:"question"`
	Choices   []string `json:"choices,omitempty"` // suggested answers; free text is always allowed
	ExpiresAt int64    `json:"expires_at,omitempty"`
}

// SteerData is the steer frame (hub -> node): one more user message for a
// running task. Ack: {ok} or {ok:false, code: CodeNotRunning | CodeNotImplemented}.
type SteerData struct {
	TaskID    string `json:"task_id"`
	MessageID string `json:"message_id,omitempty"`
	Text      string `json:"text"`
}

// AgentAPIData is the agent_api frame (hub -> node). Method and Path must pass
// AgentAPIAllowed; Query is the raw query string (no "?"); Body is JSON.
type AgentAPIData struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Query  string          `json:"query,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// AgentAPIReply rides in the agent_api ack next to ref_id/ok/error/code: the
// agent's HTTP status and JSON body (capped at MaxAgentAPIBody).
type AgentAPIReply struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// MaxAgentAPIBody caps an agent_api request or reply body.
const MaxAgentAPIBody = 512 << 10

// AgentAPIRoute is one allowlisted agent_api route. A "{id}" segment matches
// one segment of [A-Za-z0-9._-]{1,128}. Paths under /synus/ are served by
// synus-link itself; everything else goes to the agent's API server.
type AgentAPIRoute struct {
	Method string
	Path   string
}

// AgentAPIRoutes is the agent_api allowlist (the hub and the link both enforce it).
var AgentAPIRoutes = []AgentAPIRoute{
	{"GET", "/health/detailed"},
	{"GET", "/v1/models"},
	{"GET", "/api/model/options"},
	{"GET", "/v1/capabilities"},
	{"GET", "/v1/skills"},
	{"GET", "/v1/toolsets"},
	{"GET", "/api/sessions"},
	{"GET", "/api/sessions/{id}"},
	{"PATCH", "/api/sessions/{id}"},
	{"DELETE", "/api/sessions/{id}"},
	{"GET", "/api/sessions/{id}/messages"},
	{"GET", "/api/jobs"},
	{"POST", "/api/jobs"},
	{"GET", "/api/jobs/{id}"},
	{"PATCH", "/api/jobs/{id}"},
	{"DELETE", "/api/jobs/{id}"},
	{"POST", "/api/jobs/{id}/pause"},
	{"POST", "/api/jobs/{id}/resume"},
	{"POST", "/api/jobs/{id}/run"},
	// Synus admin routes served by the agent itself (agent/gateway/platforms/synus_admin.py).
	{"GET", "/synus/memory"},          // {files:{memory,user}, memory:{content}, user:{content}, limits}
	{"PUT", "/synus/memory"},          // {target: memory|user, content | entries}
	{"GET", "/synus/doctor"},          // {ok, checks:[{name, ok, detail, status?}]}
	{"GET", "/synus/skills"},          // {data, skills:[{name, description, category, source, trust, enabled}]}
	{"POST", "/synus/skills/install"}, // {name | url}: the agent's own installer + security scan
	{"DELETE", "/synus/skills/{id}"},  // remove a hub-installed skill
	{"GET", "/synus/platforms"},       // [{name, configured, enabled, state, error, bot_name?, pending_pairings?}]
	{"GET", "/synus/cron/outputs"},    // recent cron job outputs
	{"PUT", "/synus/mcp/{id}"},        // add/replace a hub-managed local stdio MCP server {command,args,env}
	{"DELETE", "/synus/mcp/{id}"},     // remove it
}

// AgentAPIAllowed reports whether method+path is on the agent_api allowlist.
func AgentAPIAllowed(method, path string) bool {
	if len(path) > 512 || !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.ContainsAny(path, "?#%\\") {
		return false
	}
	got := strings.Split(path[1:], "/")
	for _, r := range AgentAPIRoutes {
		if r.Method != method {
			continue
		}
		want := strings.Split(r.Path[1:], "/")
		if len(want) != len(got) {
			continue
		}
		ok := true
		for i, w := range want {
			if w == "{id}" {
				ok = segmentOK(got[i])
			} else {
				ok = w == got[i]
			}
			if !ok {
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func segmentOK(s string) bool {
	if s == "" || len(s) > 128 || s == "." {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// AgentConfigData is the agent_config frame (hub -> node). Op "get" returns the
// allowlisted keys; "set" writes Values (AgentConfigKeys only) and restarts the
// agent when needed, after the running tasks finish.
type AgentConfigData struct {
	Op     string                     `json:"op"` // get | set
	Values map[string]json.RawMessage `json:"values,omitempty"`
}

// AgentConfigReply rides in the agent_config ack.
type AgentConfigReply struct {
	Values         map[string]json.RawMessage `json:"values,omitempty"`
	Applied        []string                   `json:"applied,omitempty"`
	RestartPending bool                       `json:"restart_pending,omitempty"`
}

// AgentConfigKeys are the agent config keys the hub may read and set.
var AgentConfigKeys = []string{
	"approvals.mode",                     // "smart" (default) | "manual" | "off"
	"approvals.timeout",                  // seconds an approval waits (0 = no timeout)
	"approvals.allow_always",             // bool: offer "always allow" (default true)
	"approvals.cron_mode",                // "queue_to_chat" (default) | "deny"
	"disabled_toolsets",                  // [string]
	"platform_toolsets",                  // {platform: [string]}
	"delegation.enabled",                 // bool: accept delegations from the user's other servers
	"delegation.max_concurrent_children", // int 1..32: helpers at once (default 16)
	"web.backend",                        // string
	"mcp_servers",                        // {name: {...}} (synus-connectors stays hub-managed)
	"platforms.telegram.enabled",         // bool; the token is a sealed platform_token secret
	"platforms.discord.enabled",          // bool
	"platforms.slack.enabled",            // bool (CapGatewayBots); tokens are the sealed slack + slack_app platform_token secrets
	GatewayBotsKey,                       // {platform: {id, handle, name, label, instructions, rules}} (CapGatewayBots)
	// Phase 4: command globs (fnmatch, like "rm -rf *") the agent refuses
	// unconditionally, also under Bypass. The hub merges the bots' block
	// lists into it (httpapi/botrules_deny.go) next to the user's own entries.
	ApprovalsDenyKey, // [string]
	// The entries of approvals.deny that Synus added from bot block lists, so
	// a removed block entry removes only Synus's copy. Bookkeeping only.
	SynusBotDenyKey, // [string]
}

// GatewayBotsKey is the agent config key naming the bot that answers on each chat app (Phase 7).
// Only for a node that announced CapGatewayBots: the link renders the bot's identity into the
// prompt the agent's gateway sessions use and does NOT restart the agent for it. Value: an object
// keyed by platform (telegram, discord, slack); a platform without an entry answers as the server's
// default agent.
const GatewayBotsKey = "synus.gateway_bots"

// GatewayBotEntry is one platform's value of GatewayBotsKey (hub -> link): the bot that answers on
// that chat app. Same fields as RunBot plus the user's rules for the bot.
type GatewayBotEntry struct {
	ID           string `json:"id"`
	Handle       string `json:"handle"`
	Name         string `json:"name"`
	Label        string `json:"label,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Rules        string `json:"rules,omitempty"`
}

// Max bot fields of a GatewayBotsKey entry (the link checks again).
const (
	MaxGatewayBotInstructions = 8000
	MaxGatewayBotRules        = 4000
)

// Agent config keys of the bot block lists (Phase 4). Older links do not know
// them and refuse a set naming them (CodeNotAllowed).
const (
	ApprovalsDenyKey = "approvals.deny"
	SynusBotDenyKey  = "synus.bot_deny"
	// MaxDenyEntries / MaxDenyRunes bound approvals.deny (the link checks again).
	MaxDenyEntries = 200
	MaxDenyRunes   = 256
)

// AgentConfigKeyAllowed reports whether k is in AgentConfigKeys.
func AgentConfigKeyAllowed(k string) bool {
	for _, x := range AgentConfigKeys {
		if x == k {
			return true
		}
	}
	return false
}

// Helpers-at-once bounds for delegation.max_concurrent_children.
const (
	MinConcurrentChildren     = 1
	MaxConcurrentChildren     = 32
	DefaultConcurrentChildren = 16
)

// AgentConfigValueValid checks the value shape of keys that have one the hub
// enforces (the link checks every key again). Keys without a rule pass.
func AgentConfigValueValid(k string, v json.RawMessage) bool {
	switch k {
	case ApprovalsDenyKey, SynusBotDenyKey:
		return DenyListValid(v)
	case "delegation.max_concurrent_children":
		var x any
		d := json.NewDecoder(strings.NewReader(string(v)))
		d.UseNumber()
		if err := d.Decode(&x); err != nil || d.More() {
			return false
		}
		n, ok := x.(json.Number) // a bare JSON number, not a string
		if !ok {
			return false
		}
		i, err := n.Int64()
		return err == nil && i >= MinConcurrentChildren && i <= MaxConcurrentChildren
	}
	return true
}

// PlatformTokenEnv is the allowlist of env names a sealed platform_token
// secret may set in the agent's .env (meta.env names which one).
var PlatformTokenEnv = []string{"TELEGRAM_BOT_TOKEN", "DISCORD_BOT_TOKEN", "SLACK_BOT_TOKEN", "SLACK_APP_TOKEN"}

// SecretKindPlatformToken is the sealed secret kind for gateway platform tokens.
const SecretKindPlatformToken = "platform_token"

// DiagnosticsData is the diagnostics frame (hub -> node).
type DiagnosticsData struct {
	// Sections to collect; empty = all (Diag*).
	Sections []string `json:"sections,omitempty"`
	// Lines is the journal tail per unit (default 200, max 2000).
	Lines int `json:"lines,omitempty"`
}

// Diagnostics sections.
const (
	DiagAgentLog  = "agent_log" // journal of synus-agent
	DiagLinkLog   = "link_log"  // journal of synus-link
	DiagApplyLog  = "apply_log" // journal of the root apply/broker units
	DiagPreflight = "preflight" // synus preflight --json
	DiagRelease   = "release"   // release.json and versions
	DiagSystem    = "system"    // disk, RAM, swap, OS, uptime
)

// DiagnosticsReply rides in the diagnostics ack. Text is redacted on the node
// and capped at MaxDiagnostics bytes in total.
type DiagnosticsReply struct {
	Sections    map[string]string `json:"sections"`
	Truncated   bool              `json:"truncated,omitempty"`
	CollectedAt int64             `json:"collected_at"`
}

// MaxDiagnostics caps the total diagnostics text.
const MaxDiagnostics = 1 << 20

// RestartAgentData is the restart_agent frame. Without Force the restart waits
// until no task is running (the ack then says deferred).
type RestartAgentData struct {
	Force bool `json:"force,omitempty"`
}

// RestartAgentReply rides in the restart_agent ack.
type RestartAgentReply struct {
	Restarted bool `json:"restarted,omitempty"`
	Deferred  bool `json:"deferred,omitempty"`
}

// ScheduleRunData is the schedule_run frame (node -> hub): a cron job started a
// run. The hub creates a task (node_id = this node) in the node's "Scheduled"
// thread and answers schedule_run_ack; the run then reports through the usual
// task events (message, step, approval_request with source "schedule", task_update).
type ScheduleRunData struct {
	RequestID  string `json:"request_id"` // idempotency key (the agent's run id)
	ScheduleID string `json:"schedule_id"`
	Name       string `json:"name,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	// OriginThread is the chat that created the cron job (job field
	// synus_origin_thread), when known. The hub puts the run there when the
	// chat still exists, belongs to the node's owner and targets this node.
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

// Ack codes (ack.code) and REST error codes added in v3.3.
const (
	// CodeNotImplemented: the frame or route is known but not built on this side yet.
	CodeNotImplemented = "not_implemented"
	// CodeBusy: an update was refused because a task is running. Retry later;
	// it is not an update failure.
	CodeBusy = "busy"
	// CodeNotRunning: steer/respond for a task the node is not running.
	CodeNotRunning = "not_running"
	// CodeNotAllowed: agent_api route or agent_config key not on the allowlist.
	CodeNotAllowed = "not_allowed"
	// CodeNoServerReady (409): the chosen (or only) server cannot take the run
	// now. Body: NoServerReady. The hub never falls back to the cloud silently.
	CodeNoServerReady = "no_server_ready"
)

// No-server-ready reasons (NoServerReady.Reason).
const (
	ReasonOffline    = "offline"      // the server is not connected
	ReasonInstalling = "installing"   // install not finished (installing / pending_host_confirm)
	ReasonUpdating   = "updating"     // an update is being applied
	ReasonAgentDown  = "agent_down"   // the link is up but the agent is not healthy
	ReasonError      = "error"        // the install failed (node status error)
	ReasonNoModelKey = "no_model_key" // no usable model key on the server or through the hub proxy
)

// NoServerReady is the extra content of a 409 no_server_ready error object:
// {"error":{"code":"no_server_ready","message",node_id,node_name,reason,cloud_available}}.
// With CloudAvailable the panel offers "Run in Synus cloud this time" (re-post
// with node_id "cloud") and "Wait".
type NoServerReady struct {
	NodeID         string `json:"node_id,omitempty"`
	NodeName       string `json:"node_name,omitempty"`
	Reason         string `json:"reason"`
	CloudAvailable bool   `json:"cloud_available"`
}

// InstallReportData is the body of POST /api/node/install-report
// (Authorization: Bearer <join token or node token>), as install.sh sends it.
// Error is empty while things go well; Phase "done" with an empty Error is
// success; Phase "done" with ErrorCode agent_missing|agent_install_failed|
// agent_unhealthy means the link is connected but the agent needs a retry.
// The hub maps it to contracts.InstallReport (Failed = ErrorCode or Error set
// and Phase != "done"; for "done" with an agent_* code the node stays online and
// only InstallError is recorded) and caps/redacts LogTail again.
type InstallReportData struct {
	Phase            string            `json:"phase,omitempty"`      // InstallPhase*
	Error            string            `json:"error,omitempty"`      // short human message (redacted)
	ErrorCode        string            `json:"error_code,omitempty"` // SYNUS_ERROR code, e.g. "apt_locked", "low_memory"
	LogTail          string            `json:"log_tail,omitempty"`   // last ~60 lines, redacted on the node, <= 8 KiB; only with an error
	OS               string            `json:"os,omitempty"`
	Arch             string            `json:"arch,omitempty"`
	LinkVersion      string            `json:"link_version,omitempty"`
	AgentVersion     string            `json:"agent_version,omitempty"`
	InstallerVersion string            `json:"installer_version,omitempty"`
	InstallOpts      InstallReportOpts `json:"install_opts,omitempty"`
}

// InstallReportOpts are the options the installer ran with (install_opts in the
// report). Superset of contracts.InstallOpts; Swap is "auto"|"off"|"" and
// maps to InstallOpts.NoSwap when "off" (or NoSwap is set).
type InstallReportOpts struct {
	AllowApt    bool   `json:"allow_apt,omitempty"`
	WithDocker  bool   `json:"with_docker,omitempty"`
	WithBrowser bool   `json:"with_browser,omitempty"`
	NoSwap      bool   `json:"no_swap,omitempty"`
	Swap        string `json:"swap,omitempty"`
	Reregister  bool   `json:"reregister,omitempty"`
}

// Installer phases (node.install_phase), the values install.sh reports.
const (
	InstallPhaseConnecting      = "connecting"       // preflight, registering, waiting for the link's first hello
	InstallPhaseInstallingDeps  = "installing_deps"  // swap, apt packages, runtime dependencies
	InstallPhaseInstallingAgent = "installing_agent" // Hermes agent install
	InstallPhaseStarting        = "starting"         // starting services, waiting for ctl/link-ok
	InstallPhaseDone            = "done"
)

// Hub LLM proxy (decision 2): a node calls these OpenAI/Anthropic-compatible
// endpoints with its node token instead of a provider key; the hub forwards to
// the user's hub-stored key. The link writes a HubLLMProvider provider entry
// whose base URL is <hub>/api/node/llm/openai/v1 or .../anthropic.
const (
	HubLLMProvider = "synus-hub"
	HubLLMBasePath = "/api/node/llm"
	// HubLLMSecretHeader names which hub-stored key to use (else the run's key).
	HubLLMSecretHeader = "X-Synus-Secret-Id"
	// HubLLMTaskHeader names the task the call belongs to (quota and audit).
	HubLLMTaskHeader = "X-Synus-Task-Id"
)

// NodeFileEvent is the payload of a node `file` event: the node uploaded the
// file first (POST /api/node/files, scoped to task_id) and names it by id. The
// hub checks the file belongs to the task and relays the usual {task_id, file}.
type NodeFileEvent struct {
	TaskID string `json:"task_id"`
	FileID string `json:"file_id"`
	// AgentID names the helper that wrote the file (autonomy contract 3); the
	// hub relays it so the panel can attach the file to that helper.
	AgentID string `json:"agent_id,omitempty"`
}

// DenyListValid reports whether v is a JSON list (or null) of at most
// MaxDenyEntries non-empty single-line strings of at most MaxDenyRunes runes.
func DenyListValid(v json.RawMessage) bool {
	if strings.TrimSpace(string(v)) == "null" {
		return true
	}
	var l []string
	if err := json.Unmarshal(v, &l); err != nil || len(l) > MaxDenyEntries {
		return false
	}
	for _, s := range l {
		if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > MaxDenyRunes || strings.IndexFunc(s, isCtl) >= 0 {
			return false
		}
	}
	return true
}

// isCtl: control characters (newlines included) are never part of a deny glob.
func isCtl(r rune) bool { return r < 0x20 || r == 0x7f }
