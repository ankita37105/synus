// Phase 6 client: board, work log, daily brief and Inbox (contract: docs/design/BOARD-API.md).
// Standalone on purpose (imports only ./client) so it also loads from a bot-first shell.
import { request } from './client';

export type BoardStatus = 'todo' | 'in_progress' | 'blocked' | 'done';
export const BOARD_STATUSES: readonly BoardStatus[] = ['todo', 'in_progress', 'blocked', 'done'];

export interface BoardItem {
	id: string;
	/** a project id or a bot id */
	board_id: string;
	title: string;
	status: BoardStatus;
	/** '' = unassigned */
	assignee_bot_id: string;
	/** set while blocked */
	blocked_reason: string;
	/** optional task id / thread id / path / URL */
	ref: string;
	sort: number;
	/** unix seconds */
	created_at: number;
	updated_at: number;
}

export interface BoardMeta {
	id: string;
	kind: 'project' | 'bot';
	name: string;
}

export interface BoardList {
	board: BoardMeta;
	items: BoardItem[];
}

export interface BoardItemInput {
	title: string;
	status?: BoardStatus;
	assignee_bot_id?: string;
	blocked_reason?: string;
	ref?: string;
}
export type BoardItemPatch = Partial<Pick<BoardItem, 'title' | 'status' | 'assignee_bot_id' | 'blocked_reason' | 'ref' | 'sort'>>;
export interface BoardMove {
	status: BoardStatus;
	sort?: number;
	blocked_reason?: string;
}

export type WorkLogKind = 'task' | 'routine_run' | 'bot_link' | 'board';
export type WorkLogOrigin = 'user' | 'routine' | 'bot' | 'trigger' | 'delegate';
export interface WorkLogEntry {
	id: string;
	kind: WorkLogKind;
	origin?: WorkLogOrigin;
	title: string;
	status: string;
	summary: string;
	/** unix seconds */
	at: number;
	thread_id: string;
	task_id: string;
}
export interface WorkLogPage {
	entries: WorkLogEntry[];
	next_before: number | null;
}

export interface BriefItem {
	kind: string;
	title: string;
	text: string;
	bot_id: string;
	thread_id?: string;
	task_id?: string;
	item_id?: string;
	at: number;
}
export interface Brief {
	since: number;
	generated_at: number;
	quiet: boolean;
	sections: { happened: BriefItem[]; needs_you: BriefItem[]; blocked: BriefItem[] };
}
export interface BriefSettings {
	enabled: boolean;
	/** "HH:MM" local to tz */
	time: string;
	tz: string;
}

export type InboxKind = 'approval' | 'blocked' | 'failed_run' | 'routine_result';
export interface InboxItem {
	id: string;
	kind: InboxKind;
	title: string;
	text: string;
	bot_id: string;
	thread_id: string;
	task_id: string;
	item_id: string;
	at: number;
	/** how many runs the row stands for (repeated failures of one chat collapse into one row) */
	count?: number;
	/** every dismissable id behind the row (failed runs and routine results) */
	ids?: string[];
	/** false for approvals and blocked items: they stay until resolved */
	dismissable?: boolean;
}
export interface InboxCounts {
	approvals: number;
	blocked: number;
	failed: number;
	results: number;
}
export interface Inbox {
	items: InboxItem[];
	counts: InboxCounts;
}

/** the little the board needs to know about a bot (a subset of GET /api/bots) */
export interface BoardBot {
	id: string;
	name: string;
	avatar?: { shape?: string; color?: number };
}

const enc = encodeURIComponent;

export async function listBoard(boardId: string, f: { status?: BoardStatus; assignee?: string } = {}): Promise<BoardList> {
	const p = new URLSearchParams();
	if (f.status) p.set('status', f.status);
	if (f.assignee) p.set('assignee', f.assignee);
	const qs = p.toString();
	const r = await request<Partial<BoardList>>(`/api/boards/${enc(boardId)}/items${qs ? `?${qs}` : ''}`);
	return { board: r?.board ?? { id: boardId, kind: 'project', name: '' }, items: r?.items ?? [] };
}
export async function addBoardItem(boardId: string, body: BoardItemInput): Promise<BoardItem> {
	return (await request<{ item: BoardItem }>(`/api/boards/${enc(boardId)}/items`, { method: 'POST', body })).item;
}
export async function patchBoardItem(id: string, patch: BoardItemPatch): Promise<BoardItem> {
	return (await request<{ item: BoardItem }>(`/api/board-items/${enc(id)}`, { method: 'PATCH', body: patch })).item;
}
export async function moveBoardItem(id: string, move: BoardMove): Promise<BoardItem> {
	return (await request<{ item: BoardItem }>(`/api/board-items/${enc(id)}/move`, { method: 'POST', body: move })).item;
}
export async function deleteBoardItem(id: string): Promise<void> {
	await request<void>(`/api/board-items/${enc(id)}`, { method: 'DELETE' });
}

export async function getWorklog(botId: string, o: { before?: number; limit?: number } = {}): Promise<WorkLogPage> {
	const p = new URLSearchParams();
	if (o.before) p.set('before', String(Math.floor(o.before)));
	if (o.limit) p.set('limit', String(Math.min(100, Math.floor(o.limit))));
	const qs = p.toString();
	const r = await request<Partial<WorkLogPage>>(`/api/bots/${enc(botId)}/worklog${qs ? `?${qs}` : ''}`);
	return { entries: r?.entries ?? [], next_before: r?.next_before ?? null };
}

export async function getBrief(): Promise<Brief> {
	const r = await request<Partial<Brief>>('/api/brief');
	const s = r?.sections;
	const sections = { happened: s?.happened ?? [], needs_you: s?.needs_you ?? [], blocked: s?.blocked ?? [] };
	return {
		since: r?.since ?? 0,
		generated_at: r?.generated_at ?? 0,
		quiet: r?.quiet ?? !(sections.happened.length || sections.needs_you.length || sections.blocked.length),
		sections
	};
}
export async function getBriefSettings(): Promise<BriefSettings> {
	const r = await request<Partial<BriefSettings>>('/api/me/brief-settings');
	return { enabled: r?.enabled ?? false, time: r?.time || '08:00', tz: r?.tz || '' };
}
export async function saveBriefSettings(s: BriefSettings): Promise<BriefSettings> {
	const r = await request<Partial<BriefSettings>>('/api/me/brief-settings', { method: 'PUT', body: s });
	return { enabled: r?.enabled ?? s.enabled, time: r?.time || s.time, tz: r?.tz || s.tz };
}

export async function getInbox(): Promise<Inbox> {
	const r = await request<Partial<Inbox>>('/api/inbox');
	const items = r?.items ?? [];
	const n = (k: InboxKind) => items.filter((i) => i.kind === k).length;
	return {
		items,
		counts: {
			approvals: r?.counts?.approvals ?? n('approval'),
			blocked: r?.counts?.blocked ?? n('blocked'),
			failed: r?.counts?.failed ?? n('failed_run'),
			results: r?.counts?.results ?? n('routine_result')
		}
	};
}

/** hide failed runs / routine results for good (new failures still show) */
export async function dismissInbox(sel: { ids: string[] } | { kind: 'failed_run' | 'routine_result' }): Promise<void> {
	await request('/api/inbox/dismiss', { method: 'POST', body: sel });
}

/** bots for names and avatars; empty when the hub has no bots API (the board then shows ids) */
export async function listBoardBots(): Promise<BoardBot[]> {
	try {
		const r = await request<{ bots?: BoardBot[] }>('/api/bots');
		return r?.bots ?? [];
	} catch {
		return [];
	}
}
