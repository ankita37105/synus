// Wire types for the Synus hub, mirroring docs/SYNUS-API.md.

export interface User {
	id: string;
	email: string;
	name: string;
	created_at: string | number;
	is_admin?: boolean;
}

export interface Onboarding {
	has_model: boolean;
	has_node: boolean;
	has_agent_name: boolean;
}

export type AvatarShape = 'orb' | 'square' | 'blob' | 'spark';
export interface Avatar {
	shape: AvatarShape;
	color: string;
}
export interface Agent {
	name: string;
	avatar: Avatar;
}

// ---- Bots (Phase 1, docs/SYNUS-API.md "Bots") ----
export type BotAvatarShape = 'orb' | 'square' | 'blob' | 'spark' | 'diamond' | 'hex' | 'petal' | 'ring';
export interface BotAvatarWire {
	shape: BotAvatarShape;
	/** palette index 1..10 (--av-1..--av-10) */
	color: number;
	/** hex of a migrated profile; cleared when a palette colour is set */
	legacy_color?: string;
}
export type MemoryPolicy = 'shared+private' | 'private';
export interface Bot {
	id: string;
	handle: string;
	name: string;
	label: string;
	instructions: string;
	avatar: BotAvatarWire;
	folder_id: string | null;
	/** the project this bot works in; null = none. The main bot never has one. */
	project_id?: string | null;
	pinned: boolean;
	hidden: boolean;
	sort: number;
	/** "" = Auto / account default */
	model: string;
	/** "" = Auto server, "cloud" = Synus cloud, else a server id */
	node_id: string;
	notify: boolean;
	is_default: boolean;
	dm_thread_id: string | null;
	memory_policy: MemoryPolicy;
	created_at: number;
	updated_at: number;
	archived_at: number | null;
}
export interface BotFolder {
	id: string;
	name: string;
	sort: number;
	collapsed: boolean;
}
export interface CreateBotBody {
	name: string;
	label?: string;
	instructions?: string;
	avatar?: { shape: BotAvatarShape; color: number };
	model?: string;
	node_id?: string;
	notify?: boolean;
	memory_policy?: MemoryPolicy;
	folder_id?: string | null;
	project_id?: string | null;
	pinned?: boolean;
}
export type BotPatch = Partial<
	Pick<Bot, 'name' | 'label' | 'instructions' | 'folder_id' | 'project_id' | 'pinned' | 'hidden' | 'sort' | 'model' | 'node_id' | 'notify' | 'memory_policy'>
> & { avatar?: { shape: BotAvatarShape; color: number }; archived?: boolean };
export type ThreadKind = 'dm' | 'topic' | 'routine' | 'channel';
export type AuthorKind = 'user' | 'bot' | 'system';
export type TaskOrigin = 'user' | 'routine' | 'bot' | 'trigger' | 'delegate';

export type NodeStatus =
	| 'pending_host_confirm'
	| 'installing'
	| 'online'
	| 'offline'
	| 'error'
	| 'updating';

export interface Resources {
	cpu_pct: number;
	mem_used_mb: number;
	mem_total_mb: number;
	disk_used_gb: number;
	disk_total_gb: number;
}

export interface SynusNode {
	id: string;
	name: string;
	host: string;
	port: number;
	status: NodeStatus;
	host_fingerprint: string;
	pubkey: string;
	/** Hub-reported fingerprint of pubkey. Display-only: the UI recomputes it locally. */
	pubkey_fingerprint?: string;
	agent_version: string;
	resources: Resources | null;
	last_seen: string | number | null;
	created_at: string | number;

	/** v3.3 install and health fields (all optional; absent on older hubs) */
	install_phase?: InstallPhase | string;
	install_error?: string;
	install_log_tail?: string;
	install_opts?: InstallOpts;
	link_version?: string;
	update_failed?: Record<string, string>;
	agent_ok?: boolean;
	os?: string;
	arch?: string;
	caps?: string[];
	/** SSH host key algorithm, e.g. "ssh-ed25519" (host confirmation) */
	host_key_type?: string;
	/** fleet routing: tags and role the user gave this server (PATCH /api/nodes/{id} {tags, role}) */
	tags?: string[];
	role?: string;
	/** how busy the server is (contract 6.1); absent on older hubs */
	capacity?: NodeCapacity;
}

export type InstallPhase = 'connecting' | 'connecting_hub' | 'installing_deps' | 'installing_agent' | 'starting' | 'done';

/** installer options a user can pick (POST /api/nodes, /join-token, /retry-install) */
export interface InstallOpts {
	with_docker?: boolean;
	with_browser?: boolean;
	no_swap?: boolean;
}

/** body of the 409 no_server_ready error: offer "Run in Synus cloud this time" (re-post with node_id "cloud") and "Wait" */
export interface NoServerReady {
	node_id?: string;
	node_name?: string;
	reason: 'offline' | 'installing' | 'updating' | 'agent_down' | 'error' | 'no_model_key';
	cloud_available: boolean;
}

/** approval choices (respond.choice); privileged approvals only allow once and deny */
export type ApprovalChoice = 'once' | 'session' | 'always' | 'deny';

export interface PrivilegedAction {
	verb: string;
	args?: string[];
	path?: string;
	detail?: string;
	size?: number;
	sha256?: string;
}

/** clarify_request sync event payload; answer with respond {approval_id: clarify_id, decision:"answer", text} */
export interface ClarifyPayload {
	task_id: string;
	clarify_id: string;
	question: string;
	choices?: string[];
	expires_at?: number;
	/** 'vault_login': show the login form card instead of a free-text answer */
	form?: 'vault_login';
	origin?: string;
	suggested_label?: string;
	/** the subagent that asked (docs/agent-panel-contract.md); absent = the task's root agent */
	agent_id?: string;
}

export interface NodeAuth {
	type: 'password' | 'key';
	password?: string;
	private_key?: string;
	passphrase?: string;
	/** key login (or a different password) plus sudo: the password sudo asks for */
	sudo_password?: string;
}
export interface CreateNodeBody {
	name: string;
	host: string;
	port: number;
	username: string;
	auth: NodeAuth;
	install_opts?: InstallOpts;
}

export type Provider =
	| 'openai'
	| 'anthropic'
	| 'openrouter'
	| 'google'
	| 'xai'
	| 'groq'
	| 'deepseek'
	| 'mistral'
	| 'together'
	| 'fireworks'
	| 'ollama'
	| 'custom';

/** Where a model key lives: "hub" = encrypted on Synus (no server needed), "node" = sealed to the user's server. */
export type KeyStorage = 'hub' | 'node';
export type ApiStyle = 'openai_chat' | 'openai_responses' | 'anthropic_messages';

export interface ModelMeta {
	provider: Provider;
	base_url?: string;
	default_model?: string;
	/** absent = "node" (older keys) */
	storage?: KeyStorage;
	api_style?: ApiStyle;
}

/** One selectable model from GET /api/models. */
export interface HubModel {
	secret_id: string;
	provider: Provider | string;
	model: string;
	label: string;
	storage: KeyStorage | 'pool';
	/** a virtual entry for one of the user's model pools (model = its alias, no key) */
	pool?: boolean;
	/** the hub's virtual "auto" entry (model "auto", no key): the hub picks per message */
	auto?: boolean;
}
export interface KeyTestResult {
	ok: boolean;
	models?: string[];
	error?: string;
}

/** A file the user uploaded or the agent created (GET /api/files). */
export interface FileInfo {
	id: string;
	name: string;
	mime: string;
	size: number;
	created_at: string | number;
	task_id?: string;
	thread_id?: string;
}
export interface FilePayload {
	task_id?: string;
	file: FileInfo;
	/** the subagent that wrote the file, when known (docs/agent-panel-contract.md) */
	agent_id?: string;
}
export interface EnvMeta {
	site_url: string;
	note?: string;
}
export interface Secret<M = ModelMeta | EnvMeta> {
	id: string;
	kind: 'model' | 'env';
	label: string;
	meta: M;
	nodes: string[];
	created_at: string | number;
	updated_at: string | number;
}
export type ModelSecret = Secret<ModelMeta>;
export type EnvSecret = Secret<EnvMeta>;

export interface Project {
	id: string;
	name: string;
	slug: string;
	/** null = "Auto": the hub pins a server when the first task starts */
	node_id: string | null;
	status: 'active' | 'archived';
	/** how many tasks of this project may run at once (contract 6.2); absent = hub default */
	max_parallel?: number;
	created_at: string | number;
	updated_at: string | number;
}

export interface Thread {
	id: string;
	title: string;
	/** may be empty/null for chats created with "Auto" */
	node_id?: string | null;
	/** null/absent = quick chat */
	project_id?: string | null;
	created_at: string | number;
	updated_at: string | number;
	/** the bot this chat belongs to (bot hubs; the default bot for pre-bot chats; a channel: its lead) */
	bot_id?: string | null;
	/** "" / absent is a topic; "channel" is a group chat of bots (Phase 3) */
	kind?: ThreadKind | '';
	/** one line of the latest message */
	last_preview?: string;
}

export interface Message {
	id: string;
	thread_id: string;
	role: 'user' | 'assistant' | 'system';
	content: string;
	task_id?: string;
	created_at: string | number;
	/** set when a running agent read this (steer) message mid-run, RFC3339 */
	read_at?: string | number;
	author_kind?: AuthorKind;
	author_bot_id?: string | null;
	/** structured part of a system line: {type:"routine_created", routine_id, ...} (Phase 2) or
	 * {line:"messaged", ...} (Phase 3). The hub sends an object; parse with routineMeta() / messageMeta(). */
	meta?: string | Record<string, unknown> | null;
	/** the user's emoji reactions; absent when none */
	reactions?: Reaction[];
	/** UI-only: still receiving deltas. */
	streaming?: boolean;
}

/** one emoji on a message: how many set it and whether the user did */
export interface Reaction {
	emoji: string;
	count: number;
	mine: boolean;
}

/** one hit of GET /api/search/messages */
export interface MessageHit {
	message_id: string;
	thread_id: string;
	thread_title: string;
	thread_kind?: string;
	bot_id: string;
	role: 'user' | 'assistant' | 'system';
	snippet: string;
	/** [start, end) offsets into `snippet`, in UTF-16 units (JS string indexes) */
	matches: [number, number][];
	created_at: string | number;
}

/** hub event `task_dismissed`: helper tasks the user cleared from the sidebar agents tree */
export interface TaskDismissedPayload {
	thread_id: string;
	task_ids: string[];
}

/** hub event `message_reaction`: the message's full reaction list after a change */
export interface ReactionPayload {
	thread_id: string;
	message_id: string;
	reactions: Reaction[];
}

export type TaskStatus = 'queued' | 'running' | 'waiting' | 'done' | 'failed' | 'stopped';
export type Mode = 'fast' | 'deep' | 'team';
export interface Task {
	id: string;
	thread_id: string;
	node_id: string;
	/** set on tasks delegated by another task (possibly on another server) */
	parent_task_id?: string | null;
	title: string;
	status: TaskStatus;
	mode: Mode;
	model: string;
	/** the hub picked the model ("Auto model"); model is the one it chose */
	auto?: boolean;
	started_at: string | number;
	finished_at?: string | number | null;
	steps_done: number;
	error?: string;
	bot_id?: string | null;
	origin?: TaskOrigin;
}

export interface Schedule {
	id: string;
	node_id: string;
	name: string;
	cron: string;
	enabled: boolean;
	next_run: string | number | null;
	last_status: string | null;
}

export type RuleMode = 'auto' | 'when_told' | 'ask' | 'hand_off';
export interface Rule {
	id: string;
	action: string;
	mode: RuleMode;
}

export interface SendMessageBody {
	content: string;
	/** a server id, "cloud" (Synus cloud) or "auto" (default) */
	node_id?: string;
	model_secret_id?: string;
	model?: string;
	mode: Mode;
	/** start (or keep) a mission on this chat with goal = content (docs/autonomy-contract.md 4.2) */
	keep_working?: boolean;
	/** save the chat's Bypass before this message's run starts */
	bypass?: boolean;
}

// ---- missions, per-chat settings, digest, unread (docs/autonomy-contract.md) ----
export type MissionState = 'active' | 'paused' | 'blocked' | 'done';
/** an agent that keeps working on a chat's goal in cycles (GET/PUT /api/threads/{id}/mission) */
/** one step of a mission plan */
export interface MissionPlanStep {
	title: string;
	state: 'pending' | 'running' | 'done' | 'blocked';
	note?: string;
}

export interface Mission {
	thread_id: string;
	goal: string;
	state: MissionState;
	/** cycles run so far (1-based number of the last one) */
	cycle: number;
	cycles_today: number;
	daily_cap: number;
	/** unix ms of the next cycle, 0 = not scheduled */
	next_wake_at: number;
	/** consecutive cycles with nothing new (the wait between cycles grows) */
	idle: number;
	last_report: string;
	/** what the mission needs from the user when blocked ("Connect Gmail") */
	needs: string[];
	/** the agent's short plan for the mission (at most 12 steps); absent on an older hub */
	plan?: MissionPlanStep[];
	updated_at: number;
	created_at?: number;
}
/** PUT /api/threads/{id}/mission; "active" with no running task starts a cycle now */
export interface MissionBody {
	goal?: string;
	state: 'active' | 'paused' | 'done';
	daily_cap?: number;
}
export interface ThreadSettings {
	/** auto-approve everything except deny rules and catastrophic commands */
	bypass: boolean;
}
export interface DigestItem {
	task_id: string;
	title: string;
	status: TaskStatus;
	summary: string;
	finished_at: number | string | null;
	files: { id: string; name: string }[];
}
export interface DigestNeed {
	task_id: string;
	kind: 'approval' | 'mission_blocked';
	text: string;
}
/** GET /api/threads/{id}/digest?since=<seq>: what happened while you were away */
export interface Digest {
	since: number;
	items: DigestItem[];
	needs_you: DigestNeed[];
	mission: Mission | null;
}
/** POST /api/tasks/{id}/agents/{aid}/followup: message a helper after it finished */
export interface FollowupAgentBody {
	text: string;
	name: string;
	goal: string;
	summary: string;
	/** paths the helper wrote */
	files: string[];
}
export interface MissionUpdatedPayload {
	thread_id: string;
	mission: Mission | null;
}

// ---- sync events ----
export interface StepPayload {
	task_id: string;
	step_id: string;
	title: string;
	state: 'running' | 'done' | 'error';
	tool?: string;
	detail?: string;
	/** preview of the tool's output (<= 2 KB), when the source sends it */
	result?: string;
	elapsed_ms: number;
}
/** Live output of a running step (a command's output while it runs, <= 4 KB per event). Ephemeral:
 * seq_id 0, never stored or replayed; the step's end event carries the final output. */
export interface StepOutputPayload {
	task_id: string;
	step_id: string;
	text: string;
}
export interface MessageReadPayload {
	thread_id?: string;
	task_id?: string;
	message_ids: string[];
	read_at: string | number;
}

export interface DeltaPayload {
	task_id: string;
	message_id: string;
	text: string;
	/** drop the text received so far for this message (the turn is retried) */
	reset?: boolean;
	/** "thinking" = a reasoning chunk (transient); absent = answer text */
	channel?: 'thinking';
}
export interface SubagentPayload {
	task_id: string;
	subagent_id: string;
	goal: string;
	state: string;
	text?: string;
}
export interface ApprovalPayload {
	task_id: string;
	approval_id: string;
	summary: string;
	command?: string;
	/** "command" (default) or "privileged" (root broker action, see privileged) */
	kind?: 'command' | 'privileged';
	choices?: ApprovalChoice[];
	privileged?: PrivilegedAction;
	/** "chat" (default) or "schedule" (queued by a cron job) */
	source?: 'chat' | 'schedule';
	expires_at?: number;
	/** set for connector side-effect tools (gmail_send, calendar_create_event, ...) */
	tool?: string;
	/** the connector tool's arguments, shown so the user sees exactly what will happen */
	args?: Record<string, unknown>;
	/** the subagent that asked (docs/agent-panel-contract.md); absent = the task's root agent */
	agent_id?: string;
}
export interface NodeStatusPayload {
	node: SynusNode | string;
	phase?: 'connecting' | 'installing_deps' | 'installing_agent' | 'starting' | 'done';
	log_line?: string;
}
export interface SecretAckPayload {
	secret_id: string;
	node_id: string;
	ok: boolean;
	error?: string;
}

export type SyncKind =
	| 'message'
	| 'message_read'
	| 'message_reaction'
	| 'task_dismissed'
	| 'delta'
	| 'step'
	| 'step_output'
	| 'subagent_delta'
	| 'approval_request'
	| 'clarify_request'
	| 'task_update'
	| 'node_status'
	| 'secret_ack'
	| 'file'
	| 'agent_spawned'
	| 'agent_updated'
	| 'agent_step'
	| 'agent_message'
	| 'agent_finished'
	| 'mission_updated'
	| 'bot_update'
	| 'bot_folder_update'
	| 'thread_rollover'
	| 'routine_updated'
	| 'routine_deleted'
	| 'routine_run'
	| 'board_item'
	| 'board_item_deleted'
	| 'board_blocked';

export interface SyncEvent {
	seq_id: number;
	thread_id?: string;
	kind: SyncKind;
	payload: unknown;
	created_at: string | number;
}

/** What the composer hands to the page when the user sends. */
export interface SendPayload {
	content: string;
	/** a server id, "cloud" (runs on Synus) or "auto" */
	nodeId: string;
	/** project for a new chat (null/'' = quick chat) */
	projectId?: string | null;
	secretId: string;
	model: string;
	mode: Mode;
	/** attachments: uploaded to /api/files right before the message is sent */
	files?: File[];
	/** "Keep working": start or keep a mission with this message as the goal */
	keepWorking?: boolean;
	/** the chat's Bypass, saved by the hub before this message's run starts (sent on a new chat's first message) */
	bypass?: boolean;
}

// ---- account, admin, announcements ----
export interface SessionInfo {
	id: string;
	created_at: string | number;
	last_seen_at?: string | number | null;
	user_agent?: string;
	/** true for the session making this request */
	current?: boolean;
}

export interface AdminStats {
	users: number;
	suspended_users: number;
	nodes: { online: number; total: number };
	tasks_today: number;
	/** false when the hub has no mailer (SYNUS_SMTP_URL unset) */
	email_codes?: boolean;
}

export interface AdminUser {
	id: string;
	email: string;
	name: string;
	created_at: string | number;
	is_admin?: boolean;
	suspended: boolean;
	/** number of servers */
	nodes: number;
}

export type AnnouncementLevel = 'info' | 'warn';
export interface Announcement {
	id: string;
	title: string;
	body: string;
	level: AnnouncementLevel;
	active: boolean;
	created_at: string | number;
	updated_at?: string | number;
}
export interface AnnouncementInput {
	title: string;
	body: string;
	level: AnnouncementLevel;
	active: boolean;
}

// ---- connectors (v3.2) ----
export type ConnectorType = 'google' | 'github' | 'mcp';
export type ConnectorStatus = 'connected' | 'expired' | 'error';
export interface Connector {
	id: string;
	type: ConnectorType | string;
	label: string;
	status: ConnectorStatus;
	account?: string;
	scopes: string[];
	created_at: string | number;
	/** number of tools the connector exposes (when the hub reports it) */
	tools?: string[];
	tool_count?: number;
	/** set when it was added from the catalog */
	catalog_id?: string;
	/** type node_mcp: the server the connector runs on */
	node_id?: string;
	/** zero-knowledge ("private") mode: sealed under a key only the user holds */
	private?: boolean;
	/** unix seconds the RAM lease ends; absent or 0 = locked */
	unlocked_until?: number;
}
/** One row of the connector activity log: which server used which connector for which tool. */
export interface ConnectorUse {
	/** unix seconds */
	at: number;
	connector_id: string;
	connector_type?: string;
	connector?: string;
	/** empty = the hub itself (cloud chat) */
	node_id: string;
	node_name?: string;
	tool: string;
	purpose: string;
	ok: boolean;
	code?: string;
}
export interface ConnectorAvailability {
	type: ConnectorType | string;
	enabled: boolean;
	scopes_available?: string[];
}
export interface ConnectorList {
	connectors: Connector[];
	available: ConnectorAvailability[];
}
export interface ConnectorTestResult {
	ok: boolean;
	tools?: string[];
	error?: string;
}
export type CatalogKind = 'remote_oauth' | 'remote_key' | 'node_local';
export interface CatalogEntry {
	id: string;
	name: string;
	category: string;
	description: string;
	icon_url?: string;
	kind: CatalogKind;
	mcp_url?: string;
	auth_header?: string;
	key_label?: string;
	docs_url: string;
	package?: string;
	command?: string;
	env?: string[];
	maintainer: string;
	license?: string;
	/** mcp_url has <placeholders> / {placeholders} the user must fill in */
	url_template?: boolean;
	/** other product names served by the same connector (search only) */
	aliases?: string[];
	notes?: string;
}
export interface McpConnectorBody {
	label: string;
	url: string;
	auth: 'none' | 'bearer' | 'header' | 'oauth';
	secret?: string;
	/** header name when auth is "header" */
	header?: string;
}

// ---- server install / repair / diagnostics ----
/** POST /api/nodes/{id}/retry-install and /repair. SSH nodes need credentials again (never stored). */
export interface RetryInstallBody {
	username?: string;
	auth?: NodeAuth;
	install_opts?: InstallOpts;
}
/** retry-install answers {node} (SSH) or {node, join_token, command} (one-command nodes). */
export interface RetryInstallResult {
	node: SynusNode;
	join_token?: string;
	command?: string;
}

/** GET /api/nodes/{id}/logs (diagnostics, redacted and size-capped by the link). */
export interface NodeLogs {
	collected_at?: number | string;
	/** journal tails by unit: agent, link, apply, ... */
	logs: Record<string, string>;
	versions?: Record<string, string>;
	agent_ok?: boolean;
	agent_error?: string;
	disk?: { used_gb?: number; total_gb?: number };
	mem?: { used_mb?: number; total_mb?: number };
	truncated?: boolean;
}
/** POST /api/nodes/{id}/restart */
export interface RestartResult {
	ok: boolean;
	error?: string;
}

// ---- managing the agent on a user's server: skills, toolsets, model options, sessions, memory,
// scheduled jobs, doctor, agent config and the Telegram/Discord gateway. The hub proxies these to
// the node over the link: GET|POST|PATCH|DELETE /api/nodes/{id}/agent/<path>,
// GET|PUT /api/nodes/{id}/agent-config, POST|DELETE /api/nodes/{id}/platform-token ----
export interface AgentSkill {
	name: string;
	description?: string;
	category?: string;
	/** false when the skill is installed but switched off in the agent's config */
	enabled?: boolean;
	/** "builtin" | "hub" | "user" ... (display only) */
	source?: string;
}

export interface AgentToolset {
	name: string;
	label?: string;
	description?: string;
	enabled: boolean;
	/** the toolset has the keys / setup it needs */
	configured?: boolean;
	tools?: string[];
}

export interface ModelProviderOption {
	slug: string;
	name?: string;
	models: string[];
	configured?: boolean;
}
export interface ModelOptions {
	providers: ModelProviderOption[];
	current_provider?: string;
	current_model?: string;
}

export interface AgentSession {
	id: string;
	title?: string | null;
	source?: string;
	model?: string;
	message_count?: number;
	started_at?: string | number | null;
	last_active?: string | number | null;
}
export interface AgentSessionMessage {
	role: 'user' | 'assistant' | 'tool' | 'system' | string;
	content: string;
	timestamp?: string | number | null;
}

/** The agent's long-term memory files (~/.hermes/memories): MEMORY.md (agent notes) and USER.md. */
export interface AgentMemoryFile {
	name: string;
	content: string;
	/** character limit the agent enforces for this file */
	limit?: number;
	updated_at?: string | number | null;
}

export interface AgentJobRepeat {
	times: number | null;
	completed: number;
}
/** One cron job from the agent's jobs API (agent/cron/jobs.py create_job). */
export interface AgentJob {
	id: string;
	name: string;
	prompt: string;
	/** the agent returns a parsed object; schedule_display is the human form */
	schedule: string | { display?: string; expr?: string; kind?: string };
	schedule_display?: string;
	enabled: boolean;
	state?: 'scheduled' | 'paused' | 'running' | string;
	next_run_at?: string | number | null;
	last_run_at?: string | number | null;
	last_status?: string | null;
	last_error?: string | null;
	skills?: string[];
	deliver?: string;
	repeat?: AgentJobRepeat;
}
export interface AgentJobInput {
	name: string;
	/** cron expression ("0 2 * * *") or the agent's shorthand ("every 2h", "30m") */
	schedule: string;
	prompt: string;
	skills?: string[];
	repeat?: number | null;
	enabled?: boolean;
}
export interface AgentJobRun {
	id: string;
	started_at: string | number;
	finished_at?: string | number | null;
	status: 'ok' | 'error' | 'running' | string;
	error?: string | null;
	/** first lines of the output */
	preview?: string;
	/** the per-server "Scheduled" chat thread the output was posted to (U15) */
	thread_id?: string;
}

export type DoctorStatus = 'ok' | 'warn' | 'fail';
export interface DoctorCheck {
	name: string;
	status: DoctorStatus;
	detail?: string;
}
export interface DoctorReport {
	ok: boolean;
	checks: DoctorCheck[];
	ran_at?: string | number;
}

export type ApprovalMode = 'smart' | 'manual' | 'off';
export type CronApprovals = 'queue_to_chat' | 'deny';
export type GatewayPlatform = 'telegram' | 'discord' | 'slack';
/** A sealed gateway token's platform: Slack has a second one, the Socket Mode app token. */
export type TokenPlatform = GatewayPlatform | 'slack_app';

export interface AgentPlatformConfig {
	enabled: boolean;
	/** user ids allowed to talk to the bot, besides paired users */
	allowed_users?: string[];
}
/** Allowlisted agent config (PUT /api/nodes/{id}/agent-config takes any subset). */
export interface AgentConfig {
	approvals: {
		mode: ApprovalMode;
		/** seconds an approval card waits before it is denied */
		timeout: number;
		/** "always allow" may be chosen on approval cards */
		allow_always?: boolean;
		/** what cron jobs do with a dangerous step */
		cron?: CronApprovals;
	};
	model?: { provider?: string; default?: string };
	disabled_toolsets: string[];
	platforms?: Partial<Record<GatewayPlatform, AgentPlatformConfig>>;
	/** helpers running at once (1..32, default 16) */
	delegation?: { max_concurrent_children?: number };
}
export type AgentConfigPatch = {
	approvals?: Partial<AgentConfig['approvals']>;
	model?: AgentConfig['model'];
	disabled_toolsets?: string[];
	platforms?: Partial<Record<GatewayPlatform, Partial<AgentPlatformConfig>>>;
	delegation?: { max_concurrent_children?: number };
};

export interface PendingPairing {
	code: string;
	user?: string;
	created_at?: string | number;
}
export interface PlatformStatus {
	platform: GatewayPlatform;
	/** a bot token is stored on the server (the value itself never leaves it) */
	token_set: boolean;
	enabled: boolean;
	state: 'not_configured' | 'disabled' | 'starting' | 'connected' | 'error';
	error?: string | null;
	bot_name?: string | null;
	pending_pairings?: PendingPairing[];
	approved_users?: number;
	/** Slack: which of its two token variables are set (names only, never values); only while one is missing */
	tokens_set?: Record<string, boolean>;
}

/** Which bot answers on one chat app of a server (GET|PUT /api/nodes/{id}/gateway-bots). */
export interface GatewayBotChoice {
	platform: GatewayPlatform;
	/** the bot that answers: the chosen one, else the default bot */
	bot_id: string;
	bot_name: string;
	/** false = the default bot answers because none was chosen */
	chosen: boolean;
}
export interface GatewayBots {
	platforms: GatewayBotChoice[];
	/** false: the server's link is too old to be told which bot answers (update the server) */
	supported: boolean;
}
/** What happened to the push after a choice was saved. */
export type GatewayBotPush = 'pushed' | 'offline' | 'old_link' | 'failed';

/** Envelope for a gateway bot token; sealed to one node like model keys (docs "Sealed envelope (v1)"). */
export interface PlatformTokenEnvelope {
	v: 1;
	id: string;
	kind: 'platform_token';
	label: string;
	platform: TokenPlatform;
	env: string;
	value: string;
	ts: number;
}

// ---- release admin (hub updates): GET /api/admin/releases, POST /api/admin/releases/rollback, POST|DELETE /api/admin/releases/pin ----
export interface AdminRelease {
	id: string;
	agent_version: string;
	link_version: string;
	/** Unix seconds when the hub archived the release. */
	added_at: number;
	/** The newest published release. */
	latest?: boolean;
	/** The release the hub is serving to servers now. A pinned release is active but not latest. */
	active?: boolean;
}

/** Staged rollout of the current release: canary servers first, then everyone. */
export interface ReleaseRollout {
	enabled: boolean;
	release_id: string;
	phase: 'canary' | 'open' | 'paused';
	paused_reason?: string;
	paused_at?: number;
	/** Minutes every canary must stay healthy on the new version. */
	soak_seconds: number;
	/** Servers the admin flagged as canaries. */
	canary_nodes: string[];
	/** The canaries in use now (flagged, or picked by the hub). */
	canaries: string[];
	/** Canary id to the unix time it became healthy on the new version. */
	healthy: Record<string, number>;
}

// ---- per-user settings: GET/PATCH /api/me/settings ----
export interface UserSettings {
	/** Update my servers automatically (never while they are running a task). Default true. */
	auto_update_servers: boolean;
}

// ---- fleet: the same job on many servers (GET /api/fleet/plans?thread_id=) ----

/** one lane of a plan: the latest attempt of one server's share of the work */
export interface FleetLane {
	plan_id: string;
	/** lane name the agent chose (a server name or tag by default) */
	label: string;
	/** server name/id, or "tag:<tag>" */
	target: string;
	/** "" while the lane waits for a free slot */
	task_id: string;
	/** 1 = first try; 2 = moved to another server because the first one went offline */
	attempt: number;
	node_id: string;
	/** a task status, or "pending" before the lane starts */
	status: TaskStatus | 'pending';
	steps_done: number;
	error?: string;
	/** the lane's result (at most 2 KB) */
	summary?: string;
	/** why it is not running yet, e.g. "waiting for site:shop.example (held by web-2)" */
	waiting?: string;
}

export interface FleetPlan {
	id: string;
	thread_id: string;
	status: 'running' | 'done' | 'stopped';
	created_at: number;
	/** the run that started the fan-out (the card is timed from its end) */
	parent_task_id?: string;
	lanes: FleetLane[];
}

/** a live exclusive lock on a resource (GET /api/fleet/claims); it always expires */
export interface FleetClaim {
	resource: string;
	holder: string;
	label: string;
	node_id: string;
	created_at: string;
	expires_at: string;
}

// ---- agent panel (docs/agent-panel-contract.md) ----
export type AgentStatus = 'queued' | 'running' | 'waiting' | 'paused' | 'done' | 'failed' | 'stopped';
/** "hermes" = a delegate_task child on the server; "task" = a delegated child task (task.parent_task_id), shown read-mostly */
export type AgentKind = 'hermes' | 'task';
export type AgentAction = 'message' | 'pause' | 'resume' | 'stop' | 'retry';

export interface AgentStep {
	step_id: string;
	title: string;
	state: 'running' | 'done' | 'error';
	tool?: string;
	/** the tool's arguments: command, url, file path (<= 2 KB), set when the step starts */
	detail?: string;
	/** preview of the tool's output (<= 2 KB), set when the step ends */
	result?: string;
	started_at: number; // unix ms
	elapsed_ms: number;
}

export interface AgentFile {
	path: string;
	action: 'read' | 'written';
	/** set when the file was uploaded to the hub (file event with agent_id); open with the files API */
	file_id?: string;
}

export interface AgentLogLine {
	/** "agent" = streamed output text, "user" = a message the user sent it, "system" = Synus notes (paused, retried...) */
	role: 'agent' | 'user' | 'system';
	text: string;
	at: number; // unix ms
}

export interface SubAgent {
	id: string;
	task_id: string;
	/** parent SubAgent id for grandchildren; null = child of the task's root agent */
	parent_id: string | null;
	kind: AgentKind;
	/** short display name: "Agent 3" by spawn order, or the name given at spawn */
	name: string;
	/** Hermes delegate role ("leaf" | "orchestrator" | free text); may be empty */
	role: string;
	goal: string;
	status: AgentStatus;
	/** title of the running step, or "" */
	current_step: string;
	/** newest last, capped at 200 on the client */
	steps: AgentStep[];
	started_at: number | null; // unix ms
	ended_at: number | null;
	tokens_in: number;
	tokens_out: number;
	cost_usd?: number;
	model: string;
	/** final summary from the agent (agent_finished), "" until then */
	summary: string;
	/** streamed output tail, capped at 64 KB on the client (oldest dropped) */
	output: string;
	files: AgentFile[];
	/** approval_id / clarify_id of the open question this agent raised; answer with api.respond */
	pending_approval?: string | null;
	error?: string;
	/** set on an agent started by retry: the agent it replaces, and 1-based attempt number */
	retry_of?: string | null;
	attempt: number;
	/** started from the panel (spawn) rather than by the agent itself */
	user_spawned: boolean;
	/** which controls the server allows right now (computed by the source; UI greys out the rest) */
	can: AgentAction[];
}

export interface AgentsSummary {
	total: number;
	running: number;
	waiting: number;
	paused: number;
	done: number;
	failed: number;
	stopped: number;
	queued: number;
	tokens_in: number;
	tokens_out: number;
	cost_usd: number;
}

export interface AgentsList {
	agents: SubAgent[];
	/** false: this task's runtime cannot run or control subagents (cloud task, old server) */
	supported: boolean;
	/** true when pause-all is in force (new spawns wait as "queued") */
	all_paused: boolean;
}

export interface SpawnAgentBody {
	goal: string;
	name?: string;
	role?: string;
	/** model id as the server knows it; omitted = the delegation default */
	model?: string;
	/** extra context handed to the child (<= 8000 chars) */
	context?: string;
}
export interface RetryAgentBody {
	/** edited goal; omitted = the same goal */
	goal?: string;
	model?: string;
	context?: string;
}

// sync payloads (kinds below are added to SyncKind)
export interface AgentSpawnedPayload { task_id: string; agent: SubAgent }
/** partial update: only the fields that changed, plus ids */
export interface AgentUpdatedPayload { task_id: string; agent_id: string; patch: Partial<SubAgent> }
export interface AgentStepPayload { task_id: string; agent_id: string; step: AgentStep }
export interface AgentMessagePayload { task_id: string; agent_id: string; line: AgentLogLine }
export interface AgentFinishedPayload {
	task_id: string;
	agent_id: string;
	status: 'done' | 'failed' | 'stopped';
	summary: string;
	error?: string;
	ended_at: number;
	tokens_in: number;
	tokens_out: number;
	cost_usd?: number;
	files: AgentFile[];
}

// ---- fleet view: every agent and task across servers and projects (GET /api/fleet) ----

/** how busy one server is: runs (top-level tasks) and helpers (sub-agents) against its limits */
export interface NodeCapacity {
	max_runs: number;
	running: number;
	queued: number;
	max_helpers: number;
	helpers_running: number;
}

export interface FleetServer {
	id: string;
	name: string;
	status: NodeStatus;
	/** null when the server is offline or runs a link too old to report it */
	capacity: NodeCapacity | null;
}

export interface FleetTask {
	id: string;
	thread_id: string;
	/** null or "" = quick chat (no project) */
	project_id: string | null;
	/** "" while the task waits for a server */
	node_id: string;
	title: string;
	status: TaskStatus;
	/** helpers working now / helpers ever started for this task */
	agents_running: number;
	agents_total: number;
	/** the task or one of its helpers is waiting for an answer or an approval */
	needs_you: boolean;
	/** optional extras the hub may send; the page copes without them */
	project_name?: string;
	updated_at?: number;
}

export interface FleetView {
	servers: FleetServer[];
	tasks: FleetTask[];
}

// ---- shared memory (docs/autonomy-contract.md section 7) ----
export type MemoryKind = 'fact' | 'decision' | 'result' | 'file' | 'preference' | 'note';
export const MEMORY_KINDS: MemoryKind[] = ['fact', 'decision', 'result', 'file', 'preference', 'note'];

export type MemoryScope = 'shared' | 'bot';

export interface Memory {
	id: string;
	text: string;
	kind: MemoryKind;
	tags: string[];
	/** 1 (minor) to 5 (key) */
	importance: number;
	project_id?: string | null;
	project_name?: string;
	node_id?: string | null;
	node_name?: string;
	task_id?: string | null;
	thread_id?: string | null;
	agent_id?: string | null;
	source?: string;
	/** search score when the list came from a query */
	score?: number;
	/** true once the hub has an embedding for it (semantic search) */
	embedded: boolean;
	/** unix ms */
	created_at: number;
	updated_at?: number;
	valid_from?: number;
	/** unix ms after which the memory is no longer current (superseded); absent = current */
	valid_to?: number;
	superseded_by?: string;
	/** "shared" = every bot reads it; "bot" = only the bot in bot_id (Phase 4) */
	scope?: MemoryScope;
	bot_id?: string | null;
}

export interface MemEntity {
	id: string;
	name: string;
	type: string;
	aliases?: string[];
	summary?: string;
	updated_at?: number;
}

export interface MemEdge {
	id?: string;
	src: string;
	dst: string;
	rel: string;
	memory_id?: string | null;
	created_at?: number;
	/** temporal facts: no longer true after this time (unix ms); absent = still true */
	valid_until?: number | null;
}

export interface MemoryFilters {
	kind?: MemoryKind | '';
	project?: string;
	server?: string;
	/** 1-100, hub default 50 */
	limit?: number;
	/** unix ms: only memories created before this (paging) */
	before?: number;
	/** only this bot's own memories (hub: ?bot=<bot id>) */
	bot?: string;
	/** shared (every bot) or bot (one bot's own) memories (hub: ?scope=) */
	scope?: MemoryScope;
}

export interface MemoryGraph {
	entity: MemEntity | null;
	entities: MemEntity[];
	edges: MemEdge[];
	memories: Memory[];
}

export interface Note {
	id: string;
	board_id?: string;
	/** "main", a helper's name, or "you" */
	author: string;
	text: string;
	/** unix ms */
	created_at: number;
}

// ---- bot rules, per-bot connector access, the reviewer's log, transcribe (Phase 4) ----
export type ReviewerMode = 'off' | 'review' | 'strict';
export interface BotRules {
	rules: string;
	allow: string[];
	block: string[];
	reviewer: ReviewerMode;
}
export const BOT_RULES_LIMITS = { rules: 4000, entries: 50, entry: 200 } as const;

export type ConnectorAccess = 'off' | 'read' | 'write';
export interface BotConnector {
	connector_id: string;
	name: string;
	type: string;
	access: ConnectorAccess;
}

export type ReviewVerdict = 'approve' | 'deny' | 'escalate';
export type ReviewSource = 'block_list' | 'allow_list' | 'connector_access' | 'reviewer' | 'cache' | 'user';
export interface BotReview {
	id: string;
	tool: string;
	summary: string;
	verdict: ReviewVerdict;
	source: ReviewSource;
	reason: string;
	model?: string;
	/** the chat was in Bypass mode, so a block here is a hard stop that Bypass cannot lift */
	bypass: boolean;
	where: 'hub' | 'node';
	task_id?: string;
	thread_id?: string;
	/** unix ms */
	created_at: number;
}
