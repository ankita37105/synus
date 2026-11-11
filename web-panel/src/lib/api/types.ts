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
}

export interface NodeAuth {
	type: 'password' | 'key';
	password?: string;
	private_key?: string;
	passphrase?: string;
}
export interface CreateNodeBody {
	name: string;
	host: string;
	port: number;
	username: string;
	auth: NodeAuth;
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
	storage: KeyStorage;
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
}

export interface Message {
	id: string;
	thread_id: string;
	role: 'user' | 'assistant' | 'system';
	content: string;
	task_id?: string;
	created_at: string | number;
	/** UI-only: still receiving deltas. */
	streaming?: boolean;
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
	started_at: string | number;
	finished_at?: string | number | null;
	steps_done: number;
	error?: string;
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
}

// ---- sync events ----
export interface StepPayload {
	task_id: string;
	step_id: string;
	title: string;
	state: 'running' | 'done' | 'error';
	tool?: string;
	detail?: string;
	elapsed_ms: number;
}
export interface DeltaPayload {
	task_id: string;
	message_id: string;
	text: string;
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
	/** set for connector side-effect tools (gmail_send, calendar_create_event, ...) */
	tool?: string;
	/** the connector tool's arguments, shown so the user sees exactly what will happen */
	args?: Record<string, unknown>;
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
	| 'delta'
	| 'step'
	| 'subagent_delta'
	| 'approval_request'
	| 'task_update'
	| 'node_status'
	| 'secret_ack'
	| 'file';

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
