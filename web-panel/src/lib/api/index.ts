// Typed endpoint helpers (see docs/SYNUS-API.md).
import { ApiError, friendlyMessage, request, type RequestOpts } from './client';
import {
	mapNewTrigger,
	mapRoutine,
	mapRun,
	mapTrigger,
	mapUsage,
	routineBody,
	type RoutineBody,
	type WireRoutine,
	type WireRoutineRun,
	type WireTrigger,
	type WireUsage
} from './routines';
import type { BotUsage, NewTrigger, Routine, RoutineRun, RoutineTrigger } from '$lib/bots/types';
import type {
	AdminRelease,
	ReleaseRollout,
	UserSettings,
	AdminStats,
	AdminUser,
	Agent,
	AgentsList,
	SpawnAgentBody,
	RetryAgentBody,
	SubAgent,
	AgentConfig,
	AgentConfigPatch,
	AgentJob,
	AgentJobInput,
	AgentJobRun,
	AgentMemoryFile,
	AgentPlatformConfig,
	AgentSession,
	AgentSessionMessage,
	AgentSkill,
	AgentToolset,
	Announcement,
	AnnouncementInput,
	ApprovalChoice,
	ApprovalMode,
	Avatar,
	CatalogEntry,
	Connector,
	ConnectorList,
	ConnectorTestResult,
	ConnectorUse,
	FleetClaim,
	FleetPlan,
	FleetView,
	CreateNodeBody,
	Digest,
	FollowupAgentBody,
	MemEntity,
	Memory,
	MemoryFilters,
	MemoryGraph,
	Mission,
	MissionBody,
	Note,
	ThreadSettings,
	DoctorCheck,
	DoctorReport,
	DoctorStatus,
	FileInfo,
	GatewayBotPush,
	GatewayBots,
	GatewayPlatform,
	TokenPlatform,
	HubModel,
	InstallOpts,
	KeyTestResult,
	McpConnectorBody,
	Message,
	Reaction,
	MessageHit,
	Mode,
	ModelOptions,
	NodeLogs,
	Onboarding,
	PendingPairing,
	PlatformStatus,
	PlatformTokenEnvelope,
	Project,
	RestartResult,
	RetryInstallBody,
	RetryInstallResult,
	Rule,
	Schedule,
	Secret,
	SendMessageBody,
	SessionInfo,
	SynusNode,
	Task,
	Thread,
	User,
	Bot,
	BotFolder,
	BotPatch,
	CreateBotBody
} from './types';

import { botControlsApi } from './botControls';

export * from './client';
export * from './botControls';
export * from './types';
export * from './board';

function normAgent(raw: unknown): Agent {
	const r = (raw ?? {}) as Record<string, unknown>;
	const a = ((r.agent as Record<string, unknown>) ?? r) as Partial<Agent>;
	return {
		name: a.name ?? '',
		avatar: a.avatar ?? { shape: 'orb', color: '#2f7bff' }
	};
}

/** "<code>: <message>" -> parts. A bare string is a message without a code. */
export function parseInstallError(s: string | undefined): { code: string; message: string } | null {
	if (!s) return null;
	const m = /^([a-z0-9_]+):\s*(.*)$/s.exec(s.trim());
	return m ? { code: m[1]!, message: m[2]! } : { code: '', message: s.trim() };
}

/** Plain-language reason for an installer / provisioner error code (falls back to the hub's message). */
const HINTS: Record<string, string> = {
	sudo_password_rejected: 'sudo rejected the password. Enter the sudo password for this user and try again.',
	sudo_password_required: 'sudo asked for a password. Enter the sudo password for this user and try again.',
	ssh_auth_failed: 'The server rejected the SSH login. Check the username, password or key.',
	apt_failed: 'Installing system packages failed. Another update may have been running; try again in a few minutes.',
	preflight_failed: 'The server didn’t pass the checks (Debian or Ubuntu, about 1 GB of memory, 5 GB of free disk).',
	unsupported_os: 'Synus supports Debian and Ubuntu servers.',
	swap_failed: 'Creating the swapfile failed. Free some disk space, or turn off the swapfile in the install options.',
	docker_failed: 'Installing Docker failed. Retry, or turn off Docker in the install options.',
	browser_deps_failed: 'Installing the browser libraries failed. Retry, or turn them off in the install options.',
	download_failed: 'The server couldn’t download Synus. Check that it can reach the internet.',
	sha_mismatch: 'A download was corrupted. Retry the install.',
	link_not_connected: 'Synus was installed, but the server couldn’t connect back to Synus. Check that it can reach this site.',
	hub_mismatch: 'This server is registered with a different Synus site. Retry to register it here.',
	join_token_invalid: 'The install command expired or was already used. Get a new one.',
	agent_missing: 'The server is connected, but the agent isn’t installed. Use Repair to install it again.',
	agent_install_failed: 'The server is connected, but installing the agent failed. Use Repair to try again.',
	agent_unhealthy: 'The server is connected, but the agent doesn’t start. Use Repair, or check the logs.',
	install_timeout: 'The install took too long and was stopped. Retry it.',
	node_timeout: 'The server never checked in after the install. Retry it.',
	install_stale: 'The install stopped responding (Synus restarted while it ran). Retry it.'
};
export function installErrorText(s: string | undefined): { code: string; text: string } | null {
	const e = parseInstallError(s);
	if (!e) return null;
	return { code: e.code, text: HINTS[e.code] ?? (e.message || 'The install didn’t finish.') };
}

function normLogs(raw: unknown): NodeLogs {
	const r = (raw ?? {}) as Record<string, unknown>;
	const src = (r.diagnostics ?? r) as Record<string, unknown>;
	const logs: Record<string, string> = {};
	const l = src.logs;
	if (l && typeof l === 'object') for (const [k, v] of Object.entries(l)) if (typeof v === 'string') logs[k] = v;
	return { ...(src as Partial<NodeLogs>), logs };
}

/** /api/tasks/{task}/agents/{agent}/{action} with both ids escaped */
const agentPath = (taskId: string, agentId: string, action: string) =>
	`/api/tasks/${encodeURIComponent(taskId)}/agents/${encodeURIComponent(agentId)}/${action}`;

export const api = {
	register: (b: { email: string; password: string; name: string }) =>
		request<{ user: User }>('/api/register', {
			method: 'POST',
			body: b,
			anonymous: true
		}),
	login: (b: { email: string; password: string }) =>
		request<{ user: User }>('/api/login', {
			method: 'POST',
			body: b,
			anonymous: true
		}),
	// The login/register response also carries a `token` for scripts; the browser ignores it (cookie auth).
	logout: () => request<void>('/api/logout', { method: 'POST', anonymous: true }),
	// the hub sends is_admin next to user (account.go), not inside it: fold it in
	me: async () => {
		const r = await request<{ user: User; onboarding: Onboarding; is_admin?: boolean; bots_enabled?: boolean }>('/api/me');
		return r?.user ? { ...r, user: { ...r.user, is_admin: !!(r.user.is_admin || r.is_admin) } } : r;
	},
	getAgent: async () => normAgent(await request('/api/agent')),
	putAgent: async (b: { name: string; avatar: Avatar }) =>
		normAgent(await request('/api/agent', { method: 'PUT', body: b })),

	nodes: async () => (await request<{ nodes: SynusNode[] }>('/api/nodes')).nodes ?? [],
	createNode: async (b: CreateNodeBody) =>
		(await request<{ node: SynusNode }>('/api/nodes', { method: 'POST', body: b })).node,
	confirmHost: async (id: string, fingerprint: string) =>
		(
			await request<{ node: SynusNode }>(`/api/nodes/${id}/confirm-host`, {
				method: 'POST',
				body: { fingerprint }
			})
		).node,
	joinToken: (name: string, install_opts?: InstallOpts) =>
		request<{ node: SynusNode; join_token: string; command: string }>('/api/nodes/join-token', {
			method: 'POST',
			body: { name, ...(install_opts ? { install_opts } : {}) }
		}),
	retryInstall: (id: string, b: RetryInstallBody) =>
		request<RetryInstallResult>(`/api/nodes/${encodeURIComponent(id)}/retry-install`, { method: 'POST', body: b }),
	repair: (id: string, b: RetryInstallBody) =>
		request<RetryInstallResult>(`/api/nodes/${encodeURIComponent(id)}/repair`, { method: 'POST', body: b }),
	/** PATCH /api/nodes/{id}: off = this server refuses tasks handed over by the user's other servers */
	setAcceptDelegations: async (id: string, accept: boolean) =>
		(await request<{ node: SynusNode }>(`/api/nodes/${encodeURIComponent(id)}`, { method: 'PATCH', body: { accept_delegations: accept } })).node,
	/** PATCH /api/nodes/{id}: tags and role used to route work across servers (either may be sent alone) */
	setNodeFleet: async (id: string, b: { tags?: string[]; role?: string }) =>
		(await request<{ node: SynusNode }>(`/api/nodes/${encodeURIComponent(id)}`, { method: 'PATCH', body: b })).node,
	/** plans (one per run_on_servers) of a chat, oldest first, each with one lane per server */
	fleetPlans: async (threadId: string) =>
		(await request<{ plans: FleetPlan[] }>(`/api/fleet/plans?thread_id=${encodeURIComponent(threadId)}`)).plans ?? [],
	stopFleetPlan: (planId: string) => request<void>(`/api/fleet/plans/${encodeURIComponent(planId)}/stop`, { method: 'POST', body: {} }),
	stopFleetLane: (planId: string, label: string) =>
		request<void>(`/api/fleet/plans/${encodeURIComponent(planId)}/lanes/${encodeURIComponent(label)}/stop`, { method: 'POST', body: {} }),
	/** GET /api/fleet: every server's capacity and every open or recent task across projects */
	fleet: async (): Promise<FleetView> => {
		const r = await request<Partial<FleetView>>('/api/fleet');
		return { servers: r?.servers ?? [], tasks: r?.tasks ?? [] };
	},
	fleetClaims: async () => (await request<{ claims: FleetClaim[] }>('/api/fleet/claims')).claims ?? [],
	/** GET /api/nodes/{id}/logs (diagnostics, redacted and size-capped by the link) */
	nodeLogs: async (id: string) => normLogs(await request(`/api/nodes/${encodeURIComponent(id)}/logs`)),
	restartNode: async (id: string) =>
		(await request<RestartResult | undefined>(`/api/nodes/${encodeURIComponent(id)}/restart`, { method: 'POST', body: {} })) ?? { ok: true },
	deleteNode: (id: string) => request<void>(`/api/nodes/${id}`, { method: 'DELETE' }),
	updateNode: (id: string) =>
		request<void>(`/api/nodes/${id}/update`, { method: 'POST', body: {} }),

	secrets: async () => (await request<{ secrets: Secret[] }>('/api/secrets')).secrets ?? [],
	createSecret: async (b: {
		/** generated in the browser; also inside the sealed envelope */
		id: string;
		kind: 'model' | 'env';
		label: string;
		meta: Secret['meta'];
		/** server-locked keys: base64 sealed envelopes per node */
		sealed?: Record<string, string>;
		/** keys stored on Synus (meta.storage "hub"): the plain value, sent over HTTPS only */
		value?: string;
	}) => (await request<{ secret: Secret }>('/api/secrets', { method: 'POST', body: b })).secret,
	updateSecret: async (
		id: string,
		b: { label?: string; meta?: Secret['meta']; sealed?: Record<string, string>; value?: string }
	) => (await request<{ secret: Secret }>(`/api/secrets/${id}`, { method: 'PUT', body: b })).secret,
	deleteSecret: (id: string) => request<void>(`/api/secrets/${id}`, { method: 'DELETE' }),
	/** Checks a hub-stored key and lists the models it can use. */
	testSecret: (id: string) =>
		request<KeyTestResult>(`/api/secrets/${encodeURIComponent(id)}/test`, { method: 'POST', body: {} }),
	models: async () => (await request<{ models: HubModel[] }>('/api/models')).models ?? [],

	// ---- files ----
	files: async (threadId?: string) =>
		(await request<{ files: FileInfo[] }>(`/api/files${threadId ? `?thread_id=${encodeURIComponent(threadId)}` : ''}`))
			.files ?? [],
	uploadFile: async (file: File, threadId?: string) => {
		const form = new FormData();
		if (threadId) form.append('thread_id', threadId);
		form.append('file', file, file.name);
		const r = await request<{ file: FileInfo } | FileInfo>('/api/files', { method: 'POST', form });
		return 'file' in r ? r.file : r;
	},
	deleteFile: (id: string) => request<void>(`/api/files/${encodeURIComponent(id)}`, { method: 'DELETE' }),

	// ---- account & sessions ----
	sessions: async () => (await request<{ sessions: SessionInfo[] }>('/api/sessions')).sessions ?? [],
	revokeSession: (id: string) =>
		request<void>(`/api/sessions/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	changePassword: (b: { current_password: string; new_password: string }) =>
		request<{ revoked_sessions?: number }>('/api/account/password', { method: 'POST', body: b }),
	deleteAccount: (password: string) =>
		request<void>('/api/account', { method: 'DELETE', body: { password } }),
	announcements: async () =>
		(await request<{ announcements: Announcement[] }>('/api/announcements')).announcements ?? [],

	// ---- admin (metadata and counts only; no secrets) ----
	adminStats: () => request<AdminStats>('/api/admin/stats'),
	adminUsers: async (q: string) =>
		request<{ users: AdminUser[]; total?: number }>(`/api/admin/users?q=${encodeURIComponent(q)}&limit=100`),
	adminSuspend: (id: string, suspend: boolean) =>
		request<AdminUser>(`/api/admin/users/${encodeURIComponent(id)}/${suspend ? 'suspend' : 'unsuspend'}`, {
			method: 'POST',
			body: {}
		}),
	adminAnnouncements: async () =>
		(await request<{ announcements: Announcement[] }>('/api/admin/announcements')).announcements ?? [],
	adminCreateAnnouncement: (b: AnnouncementInput) =>
		request<Announcement>('/api/admin/announcements', { method: 'POST', body: b }),
	adminUpdateAnnouncement: (id: string, b: Partial<AnnouncementInput>) =>
		request<Announcement>(`/api/admin/announcements/${encodeURIComponent(id)}`, { method: 'PUT', body: b }),
	adminDeleteAnnouncement: (id: string) =>
		request<void>(`/api/admin/announcements/${encodeURIComponent(id)}`, { method: 'DELETE' }),

	projects: async () => (await request<{ projects: Project[] }>('/api/projects')).projects ?? [],
	createProject: async (b: { name: string; node_id?: string }) =>
		(await request<{ project: Project }>('/api/projects', { method: 'POST', body: b })).project,
	updateProject: async (
		id: string,
		b: { name?: string; node_id?: string | null; status?: 'active' | 'archived'; max_parallel?: number }
	) =>
		(await request<{ project: Project }>(`/api/projects/${encodeURIComponent(id)}`, { method: 'PUT', body: b }))
			.project,
	deleteProject: (id: string) =>
		request<void>(`/api/projects/${encodeURIComponent(id)}`, { method: 'DELETE' }),

	// ---- bots (docs/SYNUS-API.md "Bots") ----
	bots: async (archived = false) => {
		const r = await request<{ bots?: Bot[]; folders?: BotFolder[] }>(`/api/bots${archived ? '?archived=1' : ''}`);
		return { bots: r?.bots ?? [], folders: r?.folders ?? [] };
	},
	bot: async (id: string) => (await request<{ bot: Bot }>(`/api/bots/${encodeURIComponent(id)}`)).bot,
	createBot: async (b: CreateBotBody) => (await request<{ bot: Bot }>('/api/bots', { method: 'POST', body: b })).bot,
	patchBot: async (id: string, b: BotPatch) =>
		(await request<{ bot: Bot }>(`/api/bots/${encodeURIComponent(id)}`, { method: 'PATCH', body: b })).bot,
	/** archives the bot (its chats stay); 409 default_bot / last_bot */
	archiveBot: (id: string) => request<void>(`/api/bots/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	/** makes the bot the user's main bot (409 bot_archived); chats without a bot stay with the old one */
	makeMainBot: async (id: string) =>
		(await request<{ bot: Bot }>(`/api/bots/${encodeURIComponent(id)}/default`, { method: 'PUT', body: {} })).bot,
	/** the bot's main chat, created on first call */
	botDM: (id: string) =>
		request<{ thread: Thread; created: boolean }>(`/api/bots/${encodeURIComponent(id)}/dm`, { method: 'POST', body: {} }),
	botThreads: async (id: string) =>
		(await request<{ threads: Thread[] }>(`/api/bots/${encodeURIComponent(id)}/threads`)).threads ?? [],
	botFolders: async () => (await request<{ folders: BotFolder[] }>('/api/bot-folders')).folders ?? [],
	createBotFolder: async (b: { name: string; sort?: number; collapsed?: boolean }) =>
		(await request<{ folder: BotFolder }>('/api/bot-folders', { method: 'POST', body: b })).folder,
	patchBotFolder: async (id: string, b: { name?: string; sort?: number; collapsed?: boolean }) =>
		(await request<{ folder: BotFolder }>(`/api/bot-folders/${encodeURIComponent(id)}`, { method: 'PATCH', body: b })).folder,
	deleteBotFolder: (id: string) => request<void>(`/api/bot-folders/${encodeURIComponent(id)}`, { method: 'DELETE' }),

	threads: async (botId?: string) =>
		(await request<{ threads: Thread[] }>(`/api/threads${botId ? `?bot=${encodeURIComponent(botId)}` : ''}`)).threads ?? [],
	createThread: async (b: { title?: string; node_id?: string; project_id?: string; bot_id?: string }) =>
		(await request<{ thread: Thread }>('/api/threads', { method: 'POST', body: b })).thread,
	messages: async (threadId: string) =>
		(await request<{ messages: Message[] }>(`/api/threads/${threadId}/messages`)).messages ?? [],
	/** palette message search across the user's chats and channels, newest first */
	searchMessages: async (q: string, limit = 12) =>
		(await request<{ results: MessageHit[] }>(`/api/search/messages?q=${encodeURIComponent(q)}&limit=${limit}`)).results ?? [],
	/** add (on) or remove the user's emoji reaction; answers the message's full reaction list */
	setReaction: async (messageId: string, emoji: string, on: boolean) =>
		(
			await request<{ reactions: Reaction[] }>(
				`/api/messages/${encodeURIComponent(messageId)}/reactions/${encodeURIComponent(emoji)}`,
				{ method: on ? 'PUT' : 'DELETE' }
			)
		).reactions ?? [],
	deleteThread: (id: string) => request<void>(`/api/threads/${id}`, { method: 'DELETE' }),
	sendMessage: (threadId: string, b: SendMessageBody) =>
		request<{ message: Message; task: Task }>(`/api/threads/${threadId}/messages`, {
			method: 'POST',
			body: b
		}),

	tasks: async (status?: string) =>
		(await request<{ tasks: Task[] }>(`/api/tasks${status ? `?status=${status}` : ''}`)).tasks ?? [],
	stopTask: (id: string) => request<void>(`/api/tasks/${id}/stop`, { method: 'POST', body: {} }),
	/** clear one finished helper task from the sidebar agents tree (its history stays in the chat) */
	dismissTask: (id: string) =>
		request<{ dismissed: number; task_ids: string[] }>(`/api/tasks/${encodeURIComponent(id)}/dismiss`, { method: 'POST', body: {} }),
	/** clear the finished helpers of a chat from the tree: failed, done, or all */
	dismissHelpers: (threadId: string, status: 'failed' | 'done' | 'all') =>
		request<{ dismissed: number; task_ids: string[] }>(`/api/threads/${encodeURIComponent(threadId)}/helpers/dismiss?status=${status}`, {
			method: 'POST',
			body: {}
		}),
	respond: (id: string, b: { approval_id: string; decision: 'approve' | 'deny' | 'answer'; choice?: ApprovalChoice; text?: string }) =>
		request<void>(`/api/tasks/${id}/respond`, { method: 'POST', body: b }),
	// agent panel: subagents of a task (docs/agent-panel-contract.md section 3)
	agents: (taskId: string) => request<AgentsList>(`/api/tasks/${encodeURIComponent(taskId)}/agents`),
	spawnAgent: (taskId: string, b: SpawnAgentBody) =>
		request<{ agent: SubAgent }>(`/api/tasks/${encodeURIComponent(taskId)}/agents`, { method: 'POST', body: b }),
	messageAgent: (taskId: string, agentId: string, text: string) =>
		request<{ status: 'queued' | 'rejected' }>(agentPath(taskId, agentId, 'message'), { method: 'POST', body: { text } }),
	pauseAgent: (taskId: string, agentId: string) => request<void>(agentPath(taskId, agentId, 'pause'), { method: 'POST', body: {} }),
	resumeAgent: (taskId: string, agentId: string) => request<void>(agentPath(taskId, agentId, 'resume'), { method: 'POST', body: {} }),
	stopAgent: (taskId: string, agentId: string) => request<void>(agentPath(taskId, agentId, 'stop'), { method: 'POST', body: {} }),
	retryAgent: (taskId: string, agentId: string, b: RetryAgentBody) =>
		request<{ agent: SubAgent }>(agentPath(taskId, agentId, 'retry'), { method: 'POST', body: b }),
	pauseAllAgents: (taskId: string) =>
		request<void>(`/api/tasks/${encodeURIComponent(taskId)}/agents/pause-all`, { method: 'POST', body: {} }),
	resumeAllAgents: (taskId: string) =>
		request<void>(`/api/tasks/${encodeURIComponent(taskId)}/agents/resume-all`, { method: 'POST', body: {} }),
	stopAllAgents: (taskId: string) =>
		request<void>(`/api/tasks/${encodeURIComponent(taskId)}/agents/stop-all`, { method: 'POST', body: {} }),
	/** message a helper after it finished: starts a new run on the same chat (autonomy contract 4.2) */
	followupAgent: (taskId: string, agentId: string, b: FollowupAgentBody) =>
		request<{ task_id: string }>(agentPath(taskId, agentId, 'followup'), { method: 'POST', body: b }),

	// ---- missions, per-chat settings, digest, unread (docs/autonomy-contract.md 4.2) ----
	mission: async (threadId: string) =>
		(await request<{ mission: Mission | null }>(`/api/threads/${encodeURIComponent(threadId)}/mission`))?.mission ?? null,
	setMission: async (threadId: string, b: MissionBody) =>
		(await request<{ mission: Mission | null }>(`/api/threads/${encodeURIComponent(threadId)}/mission`, { method: 'PUT', body: b }))
			?.mission ?? null,
	threadSettings: async (threadId: string): Promise<ThreadSettings> => {
		const r = await request<{ settings?: Partial<ThreadSettings> }>(`/api/threads/${encodeURIComponent(threadId)}/settings`);
		return { bypass: r?.settings?.bypass === true };
	},
	setThreadSettings: async (threadId: string, b: ThreadSettings): Promise<ThreadSettings> => {
		const r = await request<{ settings?: Partial<ThreadSettings> }>(`/api/threads/${encodeURIComponent(threadId)}/settings`, {
			method: 'PUT',
			body: { bypass: !!b.bypass }
		});
		return { bypass: (r?.settings?.bypass ?? b.bypass) === true };
	},
	markSeen: (threadId: string, seq: number) =>
		request<void>(`/api/threads/${encodeURIComponent(threadId)}/seen`, { method: 'PUT', body: { seq } }),
	digest: async (threadId: string, since: number): Promise<Digest> => {
		const r = await request<Partial<Digest>>(`/api/threads/${encodeURIComponent(threadId)}/digest?since=${Math.max(0, Math.floor(since) || 0)}`);
		return { since: r?.since ?? since, items: r?.items ?? [], needs_you: r?.needs_you ?? [], mission: r?.mission ?? null };
	},
	unread: async (): Promise<Record<string, number>> =>
		(await request<{ threads?: Record<string, number> }>('/api/unread'))?.threads ?? {},

	// ---- bot rules, connector access, reviewer log, transcribe (Phase 4; api/botControls.ts) ----
	...botControlsApi,

	// ---- shared memory and team notes (docs/autonomy-contract.md 7.3 user API) ----
	memory: async (q = '', f: MemoryFilters = {}): Promise<Memory[]> => {
		const p = new URLSearchParams();
		if (q.trim()) p.set('q', q.trim());
		if (f.kind) p.set('kind', f.kind);
		if (f.project) p.set('project', f.project);
		if (f.server) p.set('server', f.server);
		if (f.limit && f.limit > 0) p.set('limit', String(Math.min(100, Math.floor(f.limit))));
		if (f.before && f.before > 0) p.set('before', String(Math.floor(f.before)));
		if (f.bot) p.set('bot', f.bot);
		if (f.scope) p.set('scope', f.scope);
		const qs = p.toString();
		return (await request<{ memories?: Memory[] }>(`/api/memory${qs ? `?${qs}` : ''}`))?.memories ?? [];
	},
	deleteMemory: (id: string) => request<void>(`/api/memory/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	memoryEntities: async (q = ''): Promise<MemEntity[]> =>
		(await request<{ entities?: MemEntity[] }>(`/api/memory/entities${q.trim() ? `?q=${encodeURIComponent(q.trim())}` : ''}`))
			?.entities ?? [],
	memoryGraph: async (entity: string): Promise<MemoryGraph> => {
		const r = await request<Partial<MemoryGraph>>(`/api/memory/graph?entity=${encodeURIComponent(entity)}`);
		return { entity: r?.entity ?? null, entities: r?.entities ?? [], edges: r?.edges ?? [], memories: r?.memories ?? [] };
	},
	/** the live notes board of a mission thread or root task (helpers share findings here) */
	notes: async (board: string): Promise<Note[]> =>
		(await request<{ notes?: Note[] }>(`/api/notes/${encodeURIComponent(board)}`))?.notes ?? [],
	/** add a note to a board as "you"; the hub answers 201 {id} */
	addNote: async (board: string, text: string): Promise<string> =>
		(await request<{ id?: string }>(`/api/notes/${encodeURIComponent(board)}`, { method: 'POST', body: { text } }))?.id ?? '',

	// ---- routines, webhook triggers, bot usage (Phase 2) ----
	routines: async (botId: string) =>
		((await request<{ routines?: WireRoutine[] }>(`/api/bots/${encodeURIComponent(botId)}/routines`))?.routines ?? []).map(mapRoutine),
	routine: async (id: string) => mapRoutine(await request<WireRoutine>(`/api/routines/${encodeURIComponent(id)}`)),
	createRoutine: async (botId: string, b: RoutineBody) =>
		mapRoutine(await request<WireRoutine>(`/api/bots/${encodeURIComponent(botId)}/routines`, { method: 'POST', body: b })),
	/** PATCH: only the fields given */
	updateRoutine: async (id: string, b: RoutineBody) =>
		mapRoutine(await request<WireRoutine>(`/api/routines/${encodeURIComponent(id)}`, { method: 'PATCH', body: b })),
	/** save a whole edited routine */
	saveRoutine: async (r: Routine): Promise<Routine> => api.updateRoutine(r.id, routineBody(r)),
	setRoutineEnabled: (id: string, enabled: boolean): Promise<Routine> => api.updateRoutine(id, { enabled }),
	deleteRoutine: (id: string) => request<void>(`/api/routines/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	/** starts a test run; the run row comes back right away (202) */
	testRoutine: async (id: string): Promise<RoutineRun> => {
		const r = await request<{ run: WireRoutineRun }>(`/api/routines/${encodeURIComponent(id)}/test`, { method: 'POST', body: {} });
		return mapRun(r.run);
	},
	routineRuns: async (id: string, limit = 20) =>
		((await request<{ runs?: WireRoutineRun[] }>(`/api/routines/${encodeURIComponent(id)}/runs?limit=${limit}`))?.runs ?? []).map(mapRun),
	routineTriggers: async (id: string): Promise<RoutineTrigger[]> =>
		((await request<{ triggers?: WireTrigger[] }>(`/api/routines/${encodeURIComponent(id)}/triggers`))?.triggers ?? []).map(mapTrigger),
	/** the token and URL come back once and are never shown again */
	createTrigger: async (routineId: string, b: { name: string; secret?: string; per_hour?: number }): Promise<NewTrigger> =>
		mapNewTrigger(
			await request<{ trigger: WireTrigger; token: string; url: string }>(`/api/routines/${encodeURIComponent(routineId)}/triggers`, {
				method: 'POST',
				body: b
			})
		),
	updateTrigger: async (id: string, b: { name?: string; enabled?: boolean; secret?: string; per_hour?: number }) => {
		const r = await request<{ trigger?: WireTrigger } & Partial<WireTrigger>>(`/api/triggers/${encodeURIComponent(id)}`, { method: 'PATCH', body: b });
		return mapTrigger((r.trigger ?? r) as WireTrigger);
	},
	deleteTrigger: (id: string) => request<void>(`/api/triggers/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	/** "Move to routine" on a server cron job (the job is switched off on the node) */
	moveJobToRoutine: async (nodeId: string, jobId: string, botId?: string) =>
		mapRoutine(
			await request<WireRoutine>(
				`/api/nodes/${encodeURIComponent(nodeId)}/schedules/${encodeURIComponent(jobId)}/move-to-routine`,
				{ method: 'POST', body: botId ? { bot_id: botId } : {} }
			)
		),
	botUsage: async (botId: string, days = 7): Promise<BotUsage> =>
		mapUsage(await request<WireUsage>(`/api/bots/${encodeURIComponent(botId)}/usage?days=${days}`)),

	schedules: async () =>
		(await request<{ schedules: Schedule[] }>('/api/schedules')).schedules ?? [],
	setSchedule: (id: string, enabled: boolean) =>
		request<void>(`/api/schedules/${id}/${enabled ? 'enable' : 'disable'}`, {
			method: 'POST',
			body: {}
		}),
	rules: async () => (await request<{ rules: Rule[] }>('/api/rules')).rules ?? [],
	putRules: async (rules: Rule[]) =>
		(await request<{ rules: Rule[] }>('/api/rules', { method: 'PUT', body: { rules } })).rules ??
		rules
};

/** Managing the agent on a user's server (skills, toolsets, sessions, memory, jobs, doctor, config, gateway). */
const enc = encodeURIComponent;
const base = (nodeId: string) => `/api/nodes/${enc(nodeId)}`;

/**
 * The hub answers GET|POST|PUT|PATCH|DELETE /api/nodes/{id}/agent/<path> with the agent's own reply
 * as `{status, body}` (HTTP 200 as long as the node answered). Unwrap it and turn an agent error
 * into an ApiError so callers see one failure type.
 */
function unwrap<T>(r: unknown): T {
	const o = r as { status?: number; body?: unknown } | null | undefined;
	if (!o || typeof o.status !== 'number') return r as T;
	if (o.status >= 400) {
		const b = o.body as { error?: string | { code?: string; message?: string }; message?: string } | undefined;
		const e = typeof b?.error === 'string' ? { code: b.error, message: b.message } : b?.error;
		const code = e?.code ?? `http_${o.status}`;
		throw new ApiError(o.status, code, friendlyMessage(code, e?.message ?? b?.message ?? `The agent answered ${o.status}`));
	}
	return o.body as T;
}

/** One agent_api call: path is the allowlisted agent path, e.g. "/v1/skills" or "/api/jobs/{id}/run". */
async function viaAgent<T>(nodeId: string, path: string, opts: RequestOpts = {}): Promise<T> {
	return unwrap<T>(await request<unknown>(`${base(nodeId)}/agent${path}`, opts));
}

/** The proxy may pass the agent's own `{object:"list", data:[...]}` through or re-key it. */
function list<T>(r: unknown, key: string): T[] {
	if (Array.isArray(r)) return r as T[];
	const o = (r ?? {}) as Record<string, unknown>;
	const v = o[key] ?? o.data;
	return Array.isArray(v) ? (v as T[]) : [];
}

function normModelOptions(r: unknown): ModelOptions {
	const o = (r ?? {}) as Record<string, unknown>;
	const providers = list<Record<string, unknown>>(o.providers ?? [], 'providers').map((p) => ({
		slug: String(p.slug ?? p.id ?? p.name ?? ''),
		name: (p.name as string) ?? (p.label as string) ?? undefined,
		models: (Array.isArray(p.models) ? p.models : []).map((m) =>
			typeof m === 'string' ? m : String((m as Record<string, unknown>).id ?? (m as Record<string, unknown>).name ?? '')
		),
		configured: (p.configured ?? p.authenticated) as boolean | undefined
	}));
	return {
		providers: providers.filter((p) => p.slug),
		current_provider: (o.current_provider ?? o.provider) as string | undefined,
		current_model: (o.current_model ?? o.model) as string | undefined
	};
}

/** Human form of a job's schedule. */
export function scheduleText(j: Pick<AgentJob, 'schedule' | 'schedule_display'>): string {
	if (j.schedule_display) return j.schedule_display;
	if (typeof j.schedule === 'string') return j.schedule;
	return j.schedule?.display ?? j.schedule?.expr ?? '';
}
/** What to put back in the edit form. */
export function scheduleInput(j: Pick<AgentJob, 'schedule' | 'schedule_display'>): string {
	if (typeof j.schedule === 'string') return j.schedule;
	return j.schedule?.expr ?? j.schedule?.display ?? j.schedule_display ?? '';
}

// ---------- agent config <-> the allowlisted flat keys (wire.AgentConfigKeys) ----------

const get = (o: Record<string, unknown>, dotted: string): unknown => {
	if (dotted in o) return o[dotted];
	let cur: unknown = o;
	for (const k of dotted.split('.')) {
		if (cur && typeof cur === 'object' && k in (cur as Record<string, unknown>)) cur = (cur as Record<string, unknown>)[k];
		else return undefined;
	}
	return cur;
};

/** Helpers at once (delegation.max_concurrent_children): 1..32, default 16. */
export const HELPERS_MIN = 1;
export const HELPERS_MAX = 32;
export const HELPERS_DEFAULT = 16;
export type AgentDelegationConfig = { max_concurrent_children: number };
export type AgentConfigWithHelpers = AgentConfig & { delegation: AgentDelegationConfig };
export type AgentConfigPatchWithHelpers = AgentConfigPatch & { delegation?: Partial<AgentDelegationConfig> };

function helpersFrom(raw: unknown): number {
	const n = Number(raw);
	return Number.isInteger(n) && n >= HELPERS_MIN && n <= HELPERS_MAX ? n : HELPERS_DEFAULT;
}

export function configFromValues(values: Record<string, unknown> | undefined): AgentConfigWithHelpers {
	const v = values ?? {};
	const mode = get(v, 'approvals.mode');
	const platforms: Partial<Record<GatewayPlatform, AgentPlatformConfig>> = {};
	for (const p of ['telegram', 'discord', 'slack'] as const) platforms[p] = { enabled: get(v, `platforms.${p}.enabled`) === true };
	return {
		approvals: {
			mode: (mode === 'manual' || mode === 'off' ? mode : 'smart') as ApprovalMode,
			timeout: Number(get(v, 'approvals.timeout') ?? 300),
			allow_always: get(v, 'approvals.allow_always') !== false,
			cron: get(v, 'approvals.cron_mode') === 'deny' ? 'deny' : 'queue_to_chat'
		},
		disabled_toolsets: ((get(v, 'disabled_toolsets') as unknown[]) ?? []).map(String),
		platforms,
		delegation: { max_concurrent_children: helpersFrom(get(v, 'delegation.max_concurrent_children')) }
	};
}

export function patchToValues(patch: AgentConfigPatchWithHelpers): Record<string, unknown> {
	const out: Record<string, unknown> = {};
	const a = patch.approvals;
	if (a) {
		if (a.mode !== undefined) out['approvals.mode'] = a.mode;
		if (a.timeout !== undefined) out['approvals.timeout'] = a.timeout;
		if (a.allow_always !== undefined) out['approvals.allow_always'] = a.allow_always;
		if (a.cron !== undefined) out['approvals.cron_mode'] = a.cron;
	}
	const kids = patch.delegation?.max_concurrent_children;
	if (kids !== undefined) out['delegation.max_concurrent_children'] = kids;
	if (patch.disabled_toolsets) out.disabled_toolsets = patch.disabled_toolsets;
	for (const [p, v] of Object.entries(patch.platforms ?? {})) {
		if (v?.enabled !== undefined) out[`platforms.${p}.enabled`] = v.enabled;
	}
	return out;
}

function normPlatform(r: Record<string, unknown>): PlatformStatus {
	const platform = String(r.name ?? r.platform) as GatewayPlatform;
	const token_set = (r.configured ?? r.token_set) === true;
	const enabled = r.enabled === true;
	const known = ['not_configured', 'disabled', 'starting', 'connected', 'error'];
	let state = String(r.state ?? '');
	if (!known.includes(state)) state = token_set ? (enabled ? 'starting' : 'disabled') : 'not_configured';
	return {
		platform,
		token_set,
		enabled,
		state: state as PlatformStatus['state'],
		error: (r.error as string) ?? null,
		bot_name: (r.bot_name as string) ?? null,
		pending_pairings: (r.pending_pairings as PendingPairing[]) ?? [],
		approved_users: r.approved_users as number | undefined,
		tokens_set: (r.tokens_set as Record<string, boolean> | undefined) ?? undefined
	};
}

function normGatewayBots(r: unknown): GatewayBots {
	const o = (r ?? {}) as { platforms?: Record<string, unknown>[]; supported?: boolean };
	return {
		supported: o.supported !== false,
		platforms: (o.platforms ?? []).map((p) => ({
			platform: String(p.platform) as GatewayPlatform,
			bot_id: String(p.bot_id ?? ''),
			bot_name: String(p.bot_name ?? ''),
			chosen: p.chosen === true
		}))
	};
}

function normDoctor(r: unknown): DoctorReport {
	const o = (r ?? {}) as { ok?: boolean; checks?: Record<string, unknown>[]; ran_at?: string | number };
	const checks = (o.checks ?? []).map((c) => ({
		name: String(c.name ?? ''),
		status: (c.status as DoctorStatus) ?? (c.ok === false ? 'fail' : 'ok'),
		detail: c.detail as string | undefined
	}));
	return { ok: o.ok ?? checks.every((c) => c.status === 'ok'), checks, ran_at: o.ran_at };
}

// ---------- calls ----------
// Agent paths are the hub's agent_api allowlist (engine-go/internal/wire/vps.go AgentAPIRoutes).

export const agentApi = {
	skills: async (nodeId: string) => list<AgentSkill>(await viaAgent(nodeId, '/synus/skills'), 'skills'),
	/** Installs a skill by hub name or URL with the agent's own installer and security scan. */
	installSkill: (nodeId: string, name: string) =>
		viaAgent<{ ok?: boolean; status?: string; name?: string; skill?: AgentSkill; queued?: boolean }>(nodeId, '/synus/skills/install', {
			method: 'POST',
			body: { name }
		}),
	removeSkill: (nodeId: string, name: string) => viaAgent<void>(nodeId, `/synus/skills/${enc(name)}`, { method: 'DELETE' }),

	toolsets: async (nodeId: string) => list<AgentToolset>(await viaAgent(nodeId, '/v1/toolsets'), 'toolsets'),
	/** Read-only: which provider and model the agent uses, and what is available. */
	modelOptions: async (nodeId: string) => normModelOptions(await viaAgent(nodeId, '/api/model/options')),

	/** The allowlist has no query string: the agent returns its newest sessions and we cut the list. */
	sessions: async (nodeId: string, limit = 50) =>
		list<AgentSession>(await viaAgent(nodeId, '/api/sessions'), 'sessions')
			.filter((x) => !x.id.startsWith('cron_')) // cron runs are shown under Scheduled
			.slice(0, limit),
	sessionMessages: async (nodeId: string, sessionId: string) =>
		list<AgentSessionMessage>(await viaAgent(nodeId, `/api/sessions/${enc(sessionId)}/messages`), 'messages'),
	deleteSession: (nodeId: string, sessionId: string) =>
		viaAgent<void>(nodeId, `/api/sessions/${enc(sessionId)}`, { method: 'DELETE' }),

	memory: async (nodeId: string): Promise<AgentMemoryFile[]> => {
		// GET /synus/memory (agent): {files:{memory:{name}, user:{name}}, memory:{content}, user:{content}, limits:{memory, user}}
		const r = (await viaAgent<Record<string, any>>(nodeId, '/synus/memory')) ?? {};
		return (['memory', 'user'] as const).map((t) => ({
			name: String(r.files?.[t]?.name ?? (t === 'memory' ? 'MEMORY.md' : 'USER.md')),
			content: String(r[t]?.content ?? ''),
			limit: r.limits?.[t] as number | undefined,
			updated_at: undefined
		}));
	},
	/** name is the file name from memory() (MEMORY.md or USER.md). */
	putMemory: (nodeId: string, name: string, content: string) =>
		viaAgent<void>(nodeId, '/synus/memory', {
			method: 'PUT',
			body: { target: /^user(\.md)?$/i.test(name) ? 'user' : 'memory', content }
		}),

	jobs: async (nodeId: string) => list<AgentJob>(await viaAgent(nodeId, '/api/jobs'), 'jobs'),
	createJob: async (nodeId: string, b: AgentJobInput) =>
		(await viaAgent<{ job: AgentJob }>(nodeId, '/api/jobs', { method: 'POST', body: b })).job,
	updateJob: async (nodeId: string, jobId: string, b: Partial<AgentJobInput>) =>
		(await viaAgent<{ job: AgentJob }>(nodeId, `/api/jobs/${enc(jobId)}`, { method: 'PATCH', body: b })).job,
	deleteJob: (nodeId: string, jobId: string) => viaAgent<void>(nodeId, `/api/jobs/${enc(jobId)}`, { method: 'DELETE' }),
	runJob: async (nodeId: string, jobId: string) =>
		(await viaAgent<{ job: AgentJob }>(nodeId, `/api/jobs/${enc(jobId)}/run`, { method: 'POST', body: {} })).job,
	pauseJob: async (nodeId: string, jobId: string) =>
		(await viaAgent<{ job: AgentJob }>(nodeId, `/api/jobs/${enc(jobId)}/pause`, { method: 'POST', body: {} })).job,
	resumeJob: async (nodeId: string, jobId: string) =>
		(await viaAgent<{ job: AgentJob }>(nodeId, `/api/jobs/${enc(jobId)}/resume`, { method: 'POST', body: {} })).job,
	/**
	 * Past runs of one job, newest first. The agent keeps every cron run as a session
	 * (id "cron_<jobId>_<time>"), so the history is those sessions. Output also lands in the
	 * server's "Scheduled" chat thread.
	 */
	jobRuns: async (nodeId: string, jobId: string): Promise<AgentJobRun[]> => {
		type Ses = AgentSession & { ended_at?: string | number | null; end_reason?: string | null; preview?: string };
		const all = list<Ses>(await viaAgent(nodeId, '/api/sessions'), 'sessions');
		return all
			.filter((s) => s.id.startsWith(`cron_${jobId}`) || (s.source === 'cron' && (s.title ?? '').includes(jobId)))
			.map((s) => {
				const bad = !!s.end_reason && /error|fail/i.test(s.end_reason);
				return {
					id: s.id,
					started_at: (s.started_at ?? 0) as string | number,
					finished_at: s.ended_at ?? null,
					status: !s.ended_at ? 'running' : bad ? 'error' : 'ok',
					error: bad ? s.end_reason : null,
					preview: s.preview
				};
			});
	},

	doctor: async (nodeId: string) => normDoctor(await viaAgent(nodeId, '/synus/doctor')),

	platforms: async (nodeId: string) =>
		list<Record<string, unknown>>(await viaAgent(nodeId, '/synus/platforms'), 'platforms').map(normPlatform),
	/**
	 * `sealed`: base64 crypto_box_seal of a platform_token envelope, to this node's pinned key.
	 * Pasting a new token replaces the old one.
	 */
	pushPlatformToken: (nodeId: string, platform: TokenPlatform, sealed: string, id: string) =>
		request<void>(`${base(nodeId)}/platform-token`, { method: 'POST', body: { platform, sealed, id } }),

	/** Which bot answers on each chat app of this server (default bot unless one was chosen). */
	gatewayBots: async (nodeId: string): Promise<GatewayBots> => normGatewayBots(await request<unknown>(`${base(nodeId)}/gateway-bots`)),
	/** `botId` null = the default bot. `push` says whether the server was told (offline: when it reconnects). */
	setGatewayBot: async (nodeId: string, platform: GatewayPlatform, botId: string | null) => {
		const r = await request<unknown>(`${base(nodeId)}/gateway-bots`, { method: 'PUT', body: { platform, bot_id: botId ?? '' } });
		const push = ((r as { push?: { state?: string } } | null)?.push?.state ?? 'pushed') as GatewayBotPush;
		return { bots: normGatewayBots(r), push };
	},

	config: async (nodeId: string) => {
		const r = await request<{ values?: Record<string, unknown> }>(`${base(nodeId)}/agent-config`);
		return configFromValues(r?.values);
	},
	/** `restartPending`: the agent restarts once its running tasks finish. */
	putConfig: async (nodeId: string, patch: AgentConfigPatch) => {
		const r = await request<{ applied?: string[]; restart_pending?: boolean } | undefined>(`${base(nodeId)}/agent-config`, {
			method: 'PUT',
			body: { values: patchToValues(patch) }
		});
		return { applied: r?.applied ?? [], restartPending: r?.restart_pending === true };
	}
};


/** Env names the link accepts for a platform_token envelope (U12 allowlist). */
export const PLATFORM_ENV: Record<TokenPlatform, string> = {
	telegram: 'TELEGRAM_BOT_TOKEN',
	discord: 'DISCORD_BOT_TOKEN',
	slack: 'SLACK_BOT_TOKEN',
	slack_app: 'SLACK_APP_TOKEN'
};
const PLATFORM_LABEL: Record<TokenPlatform, string> = {
	telegram: 'Telegram bot token',
	discord: 'Discord bot token',
	slack: 'Slack bot token',
	slack_app: 'Slack app token'
};

export function platformTokenEnvelope(id: string, platform: TokenPlatform, value: string): PlatformTokenEnvelope {
	return {
		v: 1,
		id,
		kind: 'platform_token',
		label: PLATFORM_LABEL[platform],
		platform,
		env: PLATFORM_ENV[platform],
		value,
		ts: Math.floor(Date.now() / 1000)
	};
}

/** Release admin (hub updates): list archived releases, roll back, pin, unpin. */
export const releasesApi = {
	list: async () => (await request<{ releases: AdminRelease[] }>('/api/admin/releases')).releases ?? [],
	rollback: async () => (await request<{ release: AdminRelease }>('/api/admin/releases/rollback', { method: 'POST' })).release,
	pin: async (id: string) =>
		(await request<{ release: AdminRelease }>('/api/admin/releases/pin', { method: 'POST', body: { id } })).release,
	unpin: () => request<{ ok: boolean }>('/api/admin/releases/pin', { method: 'DELETE' }),
	rollout: async () => (await request<{ rollout: ReleaseRollout }>('/api/admin/releases/rollout')).rollout,
	setRollout: async (b: { soak_minutes: number; canary_nodes: string[] }) =>
		(await request<{ rollout: ReleaseRollout }>('/api/admin/releases/rollout', { method: 'PUT', body: b })).rollout,
	resume: async () => (await request<{ rollout: ReleaseRollout }>('/api/admin/releases/rollout/resume', { method: 'POST' })).rollout,
	skip: async () => (await request<{ rollout: ReleaseRollout }>('/api/admin/releases/rollout/skip', { method: 'POST' })).rollout
};

/** Per-user settings. */
export const settingsApi = {
	get: async () => {
		const s = await request<Partial<UserSettings>>('/api/me/settings');
		return { auto_update_servers: s.auto_update_servers !== false } satisfies UserSettings;
	},
	patch: (b: Partial<UserSettings>) => request<UserSettings>('/api/me/settings', { method: 'PATCH', body: b })
};

/** Connectors (v3.2): Google / GitHub OAuth, remote MCP servers and the catalog. */
export const connectorsApi = {
	list: async (): Promise<ConnectorList> => {
		const r = await request<Partial<ConnectorList>>('/api/connectors');
		return { connectors: r.connectors ?? [], available: r.available ?? [] };
	},
	/** OAuth start: returns where to send the browser. */
	start: (type: string, b: { scopes?: string[]; label?: string } = {}) =>
		request<{ auth_url: string }>(`/api/connectors/${encodeURIComponent(type)}/start`, { method: 'POST', body: b }),
	/** auth "oauth" answers {auth_url} (redirect the browser); every other mode answers the new connector. */
	addMcp: async (b: McpConnectorBody): Promise<{ connector?: Connector; auth_url?: string }> => {
		const r = await request<{ connector: Connector } | { auth_url: string } | Connector>('/api/connectors/mcp', { method: 'POST', body: b });
		if ('auth_url' in r && r.auth_url) return { auth_url: r.auth_url };
		return { connector: 'connector' in r ? r.connector : (r as Connector) };
	},
	remove: (id: string) => request<void>(`/api/connectors/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	/** PATCH /api/connectors/{id}: read-only mode (MCP connectors) exposes only the tools that change nothing. */
	setReadOnly: (id: string, readOnly: boolean) =>
		request<Connector>(`/api/connectors/${encodeURIComponent(id)}`, { method: 'PATCH', body: { read_only: readOnly } }),
	test: (id: string) =>
		request<ConnectorTestResult>(`/api/connectors/${encodeURIComponent(id)}/test`, { method: 'POST', body: {} }),
	/** Credential-use log ("Gmail used by server vps-3 for send_email"); connectorId narrows it to one connector. */
	activity: async (connectorId?: string, limit = 50): Promise<ConnectorUse[]> => {
		const q = `?limit=${limit}`;
		const path = connectorId ? `/api/connectors/${encodeURIComponent(connectorId)}/usage${q}` : `/api/connectors/audit${q}`;
		return (await request<{ entries?: ConnectorUse[] }>(path)).entries ?? [];
	},
	/** Private (zero-knowledge) mode. key = base64 of 32 random bytes made in the browser; the hub holds it in RAM for at most 15 minutes. */
	privateEnable: (id: string, key: string) =>
		request<{ private: boolean; unlocked_until: number }>(`/api/connectors/${encodeURIComponent(id)}/private`, { method: 'POST', body: { key } }),
	privateDisable: (id: string) =>
		request<{ private: boolean }>(`/api/connectors/${encodeURIComponent(id)}/private`, { method: 'DELETE' }),
	unlock: (id: string, key: string, ttl_s = 900) =>
		request<{ unlocked_until: number }>(`/api/connectors/${encodeURIComponent(id)}/unlock`, { method: 'POST', body: { key, ttl_s } }),
	lock: (id: string) => request<{ unlocked_until: number }>(`/api/connectors/${encodeURIComponent(id)}/unlock`, { method: 'DELETE' }),
	catalog: async (): Promise<CatalogEntry[]> => {
		const r = await request<CatalogEntry[] | { connectors?: CatalogEntry[]; catalog?: CatalogEntry[] }>('/api/connectors/catalog');
		return Array.isArray(r) ? r : (r.catalog ?? r.connectors ?? []);
	},
	/** node_local: pass node_id (the server it runs on) and env values; the hub installs it there. remote_key: pass the key; remote_oauth: answer carries auth_url. `params` fills <placeholders> of url_template entries. */
	connectCatalog: (id: string, b: { secret?: string; params?: Record<string, string>; node_id?: string; env?: Record<string, string> } = {}) =>
		request<{ auth_url?: string; connector?: Connector }>(
			`/api/connectors/catalog/${encodeURIComponent(id)}/connect`,
			{ method: 'POST', body: b }
		)
};

export type { Mode };

export const fileUrl = (id: string) => `/api/files/${encodeURIComponent(id)}/download`;
