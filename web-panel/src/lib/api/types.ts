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
	| 'custom';

export interface ModelMeta {
	provider: Provider;
	base_url?: string;
	default_model?: string;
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
	/** a server id or "auto" (default) */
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
	| 'secret_ack';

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
	/** a server id or "auto" */
	nodeId: string;
	/** project for a new chat (null/'' = quick chat) */
	projectId?: string | null;
	secretId: string;
	model: string;
	mode: Mode;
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
