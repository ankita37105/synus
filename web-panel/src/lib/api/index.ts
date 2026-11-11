// Typed endpoint helpers (see docs/SYNUS-API.md).
import { request } from './client';
import type {
	AdminStats,
	AdminUser,
	Agent,
	Announcement,
	AnnouncementInput,
	Avatar,
	CreateNodeBody,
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
		sealed: Record<string, string>;
	}) => (await request<{ secret: Secret }>('/api/secrets', { method: 'POST', body: b })).secret,
	updateSecret: async (
		id: string,
		b: { label?: string; meta?: Secret['meta']; sealed?: Record<string, string> }
	) => (await request<{ secret: Secret }>(`/api/secrets/${id}`, { method: 'PUT', body: b })).secret,
	deleteSecret: (id: string) => request<void>(`/api/secrets/${id}`, { method: 'DELETE' }),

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

export type { Mode };
