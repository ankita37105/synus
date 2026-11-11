// Typed endpoint helpers (see docs/SYNUS-API.md).
import { request } from './client';
import type {
	AdminStats,
	AdminUser,
	Agent,
	Announcement,
	AnnouncementInput,
	Avatar,
	CatalogEntry,
	Connector,
	ConnectorList,
	ConnectorTestResult,
	CreateNodeBody,
	FileInfo,
	HubModel,
	KeyTestResult,
	McpConnectorBody,
	Message,
	Mode,
	Onboarding,
	Project,
	Rule,
	Schedule,
	Secret,
	SendMessageBody,
	SessionInfo,
	SynusNode,
	Task,
	Thread,
	User
} from './types';

export * from './client';
export * from './types';

function normAgent(raw: unknown): Agent {
	const r = (raw ?? {}) as Record<string, unknown>;
	const a = ((r.agent as Record<string, unknown>) ?? r) as Partial<Agent>;
	return {
		name: a.name ?? '',
		avatar: a.avatar ?? { shape: 'orb', color: '#2f7bff' }
	};
}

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
	me: () => request<{ user: User; onboarding: Onboarding }>('/api/me'),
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
	joinToken: (name: string) =>
		request<{ node: SynusNode; join_token: string; command: string }>('/api/nodes/join-token', {
			method: 'POST',
			body: { name }
		}),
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
		b: { name?: string; node_id?: string | null; status?: 'active' | 'archived' }
	) =>
		(await request<{ project: Project }>(`/api/projects/${encodeURIComponent(id)}`, { method: 'PUT', body: b }))
			.project,
	deleteProject: (id: string) =>
		request<void>(`/api/projects/${encodeURIComponent(id)}`, { method: 'DELETE' }),

	threads: async () => (await request<{ threads: Thread[] }>('/api/threads')).threads ?? [],
	createThread: async (b: { title?: string; node_id?: string; project_id?: string }) =>
		(await request<{ thread: Thread }>('/api/threads', { method: 'POST', body: b })).thread,
	messages: async (threadId: string) =>
		(await request<{ messages: Message[] }>(`/api/threads/${threadId}/messages`)).messages ?? [],
	deleteThread: (id: string) => request<void>(`/api/threads/${id}`, { method: 'DELETE' }),
	sendMessage: (threadId: string, b: SendMessageBody) =>
		request<{ message: Message; task: Task }>(`/api/threads/${threadId}/messages`, {
			method: 'POST',
			body: b
		}),

	tasks: async (status?: string) =>
		(await request<{ tasks: Task[] }>(`/api/tasks${status ? `?status=${status}` : ''}`)).tasks ?? [],
	stopTask: (id: string) => request<void>(`/api/tasks/${id}/stop`, { method: 'POST', body: {} }),
	respond: (id: string, b: { approval_id: string; decision: 'approve' | 'deny'; text?: string }) =>
		request<void>(`/api/tasks/${id}/respond`, { method: 'POST', body: b }),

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
	test: (id: string) =>
		request<ConnectorTestResult>(`/api/connectors/${encodeURIComponent(id)}/test`, { method: 'POST', body: {} }),
	catalog: async (): Promise<CatalogEntry[]> => {
		const r = await request<CatalogEntry[] | { connectors?: CatalogEntry[]; catalog?: CatalogEntry[] }>('/api/connectors/catalog');
		return Array.isArray(r) ? r : (r.catalog ?? r.connectors ?? []);
	},
	/** remote_key: pass the key; remote_oauth: answer carries auth_url. `params` fills <placeholders> of url_template entries. */
	connectCatalog: (id: string, b: { secret?: string; params?: Record<string, string> } = {}) =>
		request<{ auth_url?: string; connector?: Connector }>(
			`/api/connectors/catalog/${encodeURIComponent(id)}/connect`,
			{ method: 'POST', body: b }
		)
};

export type { Mode };

export const fileUrl = (id: string) => `/api/files/${encodeURIComponent(id)}/download`;
