// Mock hub, Phase 6: boards, the work log, the daily brief and the Inbox (contract:
// docs/design/BOARD-API.md). Items live in memory per user (a reload starts from the seed again);
// a board is seeded the first time it is opened. Board ids are project ids or bot ids.
import { S, emit, rid, json, fail } from './state';
import { route, routes } from './router';
import type { BoardItem, BoardStatus, Brief, BriefItem, BriefSettings, InboxItem, WorkLogEntry } from '../board';

const STATUSES: BoardStatus[] = ['todo', 'in_progress', 'blocked', 'done'];
const now = () => Math.floor(Date.now() / 1000);

/** the bots the mock knows when nothing else registers GET /api/bots */
export const MOCK_BOARD_BOTS = [
	{ id: 'bot_main', name: 'Synus', avatar: { shape: 'orb', color: 6 } },
	{ id: 'bot_scout', name: 'Scout', avatar: { shape: 'hex', color: 5 } },
	{ id: 'bot_writer', name: 'Writer', avatar: { shape: 'blob', color: 9 } }
];

/** the user's bots (the Phase 1 bots mock), or the sample bots when it has none */
function botsOf(uid: string): { id: string; name: string }[] {
	const own: { id: string; name: string }[] = S.bots.filter((b) => b.user_id === uid && !b.archived_at);
	return [...own, ...MOCK_BOARD_BOTS.filter((s) => !own.some((b) => b.id === s.id))];
}
const hasBot = (uid: string, id: string) => botsOf(uid).some((b) => b.id === id);

// Board data survives a reload (localStorage, its own key: no MockState version bump).
const KEY = 'synus.mock.board';
const items = new Map<string, BoardItem[]>(); // uid -> items
const seeded = new Set<string>(); // `${uid}/${boardId}`
const briefSettings = new Map<string, BriefSettings>();
const QUIET_KEY = 'synus.mock.board.quiet';
const isQuiet = () => {
	try {
		return localStorage.getItem(QUIET_KEY) === '1';
	} catch {
		return false;
	}
};
let loadedStore = false;
function ensureLoaded() {
	if (loadedStore) return;
	loadedStore = true;
	try {
		const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(KEY);
		if (!raw) return;
		const d = JSON.parse(raw) as { items?: Record<string, BoardItem[]>; seeded?: string[]; brief?: Record<string, BriefSettings> };
		for (const [k, v] of Object.entries(d.items ?? {})) items.set(k, v);
		for (const k of d.seeded ?? []) seeded.add(k);
		for (const [k, v] of Object.entries(d.brief ?? {})) briefSettings.set(k, v);
	} catch {
		/* a broken store starts fresh */
	}
}
function persist() {
	try {
		localStorage.setItem(KEY, JSON.stringify({ items: Object.fromEntries(items), seeded: [...seeded], brief: Object.fromEntries(briefSettings) }));
	} catch {
		/* storage full or blocked: keep working in memory */
	}
}

const mineItems = (uid: string) => (ensureLoaded(), items.get(uid) ?? items.set(uid, []).get(uid)!);

/** the board's name, or null when the user has no such project or bot */
function boardOf(uid: string, id: string): { id: string; kind: 'project' | 'bot'; name: string } | null {
	const p = S.projects.find((x) => x.id === id && x.user_id === uid);
	if (p) return { id, kind: 'project', name: p.name };
	const b = botsOf(uid).find((x) => x.id === id);
	return b ? { id, kind: 'bot', name: b.name } : null;
}

function seed(uid: string, boardId: string) {
	ensureLoaded();
	const key = `${uid}/${boardId}`;
	if (seeded.has(key)) return;
	seeded.add(key);
	const t = now();
	const mk = (n: number, title: string, status: BoardStatus, assignee: string, reason = ''): BoardItem => ({
		id: rid('bi'),
		board_id: boardId,
		title,
		status,
		assignee_bot_id: assignee,
		blocked_reason: reason,
		ref: '',
		sort: n,
		created_at: t - 86_400 + n,
		updated_at: t - 3600 + n
	});
	mineItems(uid).push(
		mk(1, 'Draft the launch checklist', 'todo', 'bot_scout'),
		mk(2, 'Review open pull requests', 'in_progress', 'bot_writer'),
		mk(3, 'Publish the changelog', 'blocked', 'bot_main', 'Waiting for the API key'),
		mk(4, 'Set up the project', 'done', 'bot_main')
	);
	persist();
}

const boardItems = (uid: string, boardId: string) => mineItems(uid).filter((i) => i.board_id === boardId);

function pushItem(uid: string, item: BoardItem) {
	persist();
	emit(uid, 'board_item', { item });
}

function validTitle(v: unknown): string | null {
	const t = String(v ?? '').trim();
	return t && t.length <= 200 ? t : null;
}

function blockedBy(uid: string) {
	return mineItems(uid).filter((i) => i.status === 'blocked');
}

function workLog(botId: string): WorkLogEntry[] {
	const t = now();
	const e = (id: string, kind: WorkLogEntry['kind'], origin: WorkLogEntry['origin'], title: string, status: string, summary: string, ago: number): WorkLogEntry => ({
		id: `${kind}:${botId}:${id}`,
		kind,
		...(origin ? { origin } : {}),
		title,
		status,
		summary,
		at: t - ago,
		thread_id: '',
		task_id: ''
	});
	return [
		e('1', 'task', 'user', 'Summarise the inbox', 'done', 'Found 3 emails that need a reply.', 600),
		e('2', 'routine_run', 'routine', 'Overnight PRs', 'done', 'Nothing new to review.', 3 * 3600),
		e('3', 'board', undefined, 'Moved "Publish the changelog" to Blocked', 'blocked', 'Waiting for the API key', 5 * 3600),
		e('4', 'bot_link', 'bot', 'Asked Scout for the launch checklist', 'done', '', 26 * 3600),
		e('5', 'task', 'delegate', 'Check the staging build', 'failed', 'The build did not start.', 28 * 3600),
		e('6', 'task', 'trigger', 'Reply to the support ticket', 'done', 'Sent a short answer and linked the guide.', 30 * 3600)
	];
}

function brief(uid: string): Brief {
	const t = now();
	const briefQuiet = isQuiet();
	const blocked: BriefItem[] = briefQuiet
		? []
		: blockedBy(uid).map((i) => ({ kind: 'blocked', title: i.title, text: i.blocked_reason, bot_id: i.assignee_bot_id, item_id: i.id, at: i.updated_at }));
	const needs: BriefItem[] = briefQuiet
		? []
		: S.tasks
				.filter((x) => x.status === 'waiting' && S.threads.some((th) => th.id === x.thread_id && th.user_id === uid))
				.map((x) => ({ kind: 'approval', title: x.title, text: 'Waiting for your answer', bot_id: 'bot_main', thread_id: x.thread_id, task_id: x.id, at: t }));
	const happened: BriefItem[] = briefQuiet
		? []
		: [{ kind: 'task', title: 'Summarised your inbox', text: 'Found 3 emails that need a reply.', bot_id: 'bot_main', at: t - 600 }];
	return {
		since: t - 86_400,
		generated_at: t,
		quiet: !(blocked.length || needs.length || happened.length),
		sections: { happened, needs_you: needs, blocked }
	};
}

/** Inbox ids the user dismissed (per user) */
const dismissedInbox = new Map<string, Set<string>>();
const dismissedOf = (uid: string) => dismissedInbox.get(uid) ?? dismissedInbox.set(uid, new Set()).get(uid)!;

/** seeded recent failures: two of one chat collapse into one row, one stands alone */
const SEED_FAILS = [
	{ id: 'seed-sync-2', thread: 'seed-sync', title: 'Nightly sync', error: 'The server did not answer.', ago: 3600 },
	{ id: 'seed-sync-1', thread: 'seed-sync', title: 'Nightly sync', error: 'The server did not answer.', ago: 7200 },
	{ id: 'seed-report', thread: 'seed-report', title: 'Weekly report', error: 'The model provider rejected the key.', ago: 5400 }
];

function inbox(uid: string) {
	const t = now();
	const dis = dismissedOf(uid);
	const out: InboxItem[] = [];
	const failed = new Map<string, InboxItem>();
	const addFailed = (id: string, thread: string, title: string, error: string, at: number) => {
		if (dis.has(`failed:${id}`)) return;
		const row = failed.get(thread || title);
		if (row) {
			row.count = (row.count ?? 1) + 1;
			row.ids!.push(`failed:${id}`);
			return;
		}
		const it: InboxItem = { id: `failed:${id}`, kind: 'failed_run', title, text: error, bot_id: '', thread_id: thread, task_id: id, item_id: '', at, count: 1, ids: [`failed:${id}`], dismissable: true };
		failed.set(thread || title, it);
		out.push(it);
	};
	for (const x of S.tasks) {
		const th = S.threads.find((y) => y.id === x.thread_id && y.user_id === uid);
		if (!th) continue;
		if (x.status === 'waiting') out.push({ id: `approval:${x.id}`, kind: 'approval', title: x.title, text: 'Waiting for your answer', bot_id: '', thread_id: x.thread_id, task_id: x.id, item_id: '', at: t, count: 1, dismissable: false });
		else if (x.status === 'failed') addFailed(x.id, x.thread_id, x.title, x.error ?? 'The run did not finish.', t - 60);
	}
	for (const f of SEED_FAILS) addFailed(f.id, f.thread, f.title, f.error, t - f.ago);
	for (const i of blockedBy(uid))
		out.push({ id: `blocked:${i.id}`, kind: 'blocked', title: i.title, text: i.blocked_reason, bot_id: i.assignee_bot_id, thread_id: '', task_id: '', item_id: i.id, at: i.updated_at, count: 1, dismissable: false });
	if (!dis.has('result:routine-overnight'))
		out.push({ id: 'result:routine-overnight', kind: 'routine_result', title: 'Overnight PRs', text: 'Two PRs reviewed, both ready to merge.', bot_id: 'bot_scout', thread_id: '', task_id: '', item_id: '', at: t - 4 * 3600, count: 1, ids: ['result:routine-overnight'], dismissable: true });
	out.sort((a, b) => b.at - a.at);
	return {
		items: out,
		counts: {
			approvals: out.filter((i) => i.kind === 'approval').length,
			blocked: out.filter((i) => i.kind === 'blocked').length,
			failed: out.filter((i) => i.kind === 'failed_run').length,
			results: out.filter((i) => i.kind === 'routine_result').length
		}
	};
}

/** GET/POST /api/boards/{id}/items, PATCH/DELETE /api/board-items/{id}, move, worklog, brief, inbox */
export function registerBoardRoutes() {
	route('GET', '/api/boards/([^/]+)/items', true, ({ uid, m, q }) => {
		const id = decodeURIComponent(m[1]!);
		const b = boardOf(uid, id);
		if (!b) return fail(404, 'not_found', 'Board not found.');
		seed(uid, id);
		const status = q.get('status');
		const assignee = q.get('assignee');
		const list = boardItems(uid, id).filter((i) => (!status || i.status === status) && (!assignee || i.assignee_bot_id === assignee));
		return json(200, { board: b, items: list });
	});

	route('POST', '/api/boards/([^/]+)/items', true, ({ uid, m, body }) => {
		const id = decodeURIComponent(m[1]!);
		if (!boardOf(uid, id)) return fail(404, 'not_found', 'Board not found.');
		seed(uid, id);
		const title = validTitle(body.title);
		if (!title) return fail(400, 'invalid_title', 'Give the item a title (up to 200 characters).');
		const status = (body.status ?? 'todo') as BoardStatus;
		if (!STATUSES.includes(status)) return fail(400, 'invalid_status', 'Unknown status.');
		const assignee = String(body.assignee_bot_id ?? '');
		if (assignee && !hasBot(uid, assignee)) return fail(400, 'invalid_assignee', 'That bot does not exist.');
		const reason = String(body.blocked_reason ?? '').trim();
		if (status === 'blocked' && !reason) return fail(400, 'reason_required', 'Say what is blocking it.');
		if (mineItems(uid).length >= 5000) return fail(409, 'board_full', 'This account has reached the board limit.');
		const col = boardItems(uid, id).filter((i) => i.status === status);
		const t = now();
		const item: BoardItem = {
			id: rid('bi'),
			board_id: id,
			title,
			status,
			assignee_bot_id: assignee,
			blocked_reason: status === 'blocked' ? reason : '',
			ref: String(body.ref ?? ''),
			sort: col.reduce((n, i) => Math.max(n, i.sort), 0) + 1,
			created_at: t,
			updated_at: t
		};
		mineItems(uid).push(item);
		pushItem(uid, item);
		if (status === 'blocked') emit(uid, 'board_blocked', { item, thread_id: '' });
		return json(201, { item });
	});

	const find = (uid: string, id: string) => mineItems(uid).find((i) => i.id === id);

	route('PATCH', '/api/board-items/([^/]+)', true, ({ uid, m, body }) => {
		const item = find(uid, m[1]!);
		if (!item) return fail(404, 'not_found', 'Item not found.');
		if ('title' in body) {
			const t = validTitle(body.title);
			if (!t) return fail(400, 'invalid_title', 'Give the item a title (up to 200 characters).');
			item.title = t;
		}
		if ('assignee_bot_id' in body) {
			const a = String(body.assignee_bot_id ?? '');
			if (a && !hasBot(uid, a)) return fail(400, 'invalid_assignee', 'That bot does not exist.');
			item.assignee_bot_id = a;
		}
		if ('status' in body) {
			if (!STATUSES.includes(body.status)) return fail(400, 'invalid_status', 'Unknown status.');
			const reason = String(body.blocked_reason ?? item.blocked_reason).trim();
			if (body.status === 'blocked' && !reason) return fail(400, 'reason_required', 'Say what is blocking it.');
			item.status = body.status;
			item.blocked_reason = body.status === 'blocked' ? reason : '';
		} else if ('blocked_reason' in body && item.status === 'blocked') {
			const reason = String(body.blocked_reason ?? '').trim();
			if (!reason) return fail(400, 'reason_required', 'Say what is blocking it.');
			item.blocked_reason = reason;
		}
		if ('ref' in body) item.ref = String(body.ref ?? '');
		if (typeof body.sort === 'number') item.sort = body.sort;
		item.updated_at = now();
		pushItem(uid, item);
		return json(200, { item });
	});

	route('POST', '/api/board-items/([^/]+)/move', true, ({ uid, m, body }) => {
		const item = find(uid, m[1]!);
		if (!item) return fail(404, 'not_found', 'Item not found.');
		if (!STATUSES.includes(body.status)) return fail(400, 'invalid_status', 'Unknown status.');
		const reason = String(body.blocked_reason ?? '').trim();
		if (body.status === 'blocked' && !reason) return fail(400, 'reason_required', 'Say what is blocking it.');
		const was = item.status;
		item.status = body.status;
		item.blocked_reason = body.status === 'blocked' ? reason : '';
		item.sort =
			typeof body.sort === 'number'
				? body.sort
				: boardItems(uid, item.board_id).filter((i) => i.status === item.status && i.id !== item.id).reduce((n, i) => Math.max(n, i.sort), 0) + 1;
		item.updated_at = now();
		pushItem(uid, item);
		if (item.status === 'blocked' && was !== 'blocked') emit(uid, 'board_blocked', { item, thread_id: '' });
		return json(200, { item });
	});

	route('DELETE', '/api/board-items/([^/]+)', true, ({ uid, m }) => {
		const item = find(uid, m[1]!);
		if (!item) return fail(404, 'not_found', 'Item not found.');
		items.set(uid, mineItems(uid).filter((i) => i.id !== item.id));
		persist();
		emit(uid, 'board_item_deleted', { id: item.id, board_id: item.board_id });
		return json(204);
	});

	route('GET', '/api/bots/([^/]+)/worklog', true, ({ uid, m, q }) => {
		const id = decodeURIComponent(m[1]!);
		if (!hasBot(uid, id)) return fail(404, 'not_found', 'Bot not found.');
		const limit = Math.min(100, Math.max(1, Number(q.get('limit')) || 50));
		const before = Number(q.get('before')) || Infinity;
		const all = workLog(id).filter((e) => e.at < before);
		const page = all.slice(0, limit);
		return json(200, { entries: page, next_before: all.length > limit ? page[page.length - 1]!.at : null });
	});

	route('GET', '/api/brief', true, ({ uid }) => json(200, brief(uid)));

	route('GET', '/api/me/brief-settings', true, ({ uid }) => json(200, briefSettings.get(uid) ?? { enabled: false, time: '08:00', tz: 'UTC' }));
	route('PUT', '/api/me/brief-settings', true, ({ uid, body }) => {
		if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(String(body.time ?? ''))) return fail(400, 'invalid_time', 'Use a time like 08:00.');
		const tz = String(body.tz ?? '');
		try {
			new Intl.DateTimeFormat('en', { timeZone: tz || 'UTC' });
		} catch {
			return fail(400, 'invalid_tz', 'Unknown time zone.');
		}
		const s: BriefSettings = { enabled: body.enabled === true, time: body.time, tz: tz || 'UTC' };
		briefSettings.set(uid, s);
		persist();
		return json(200, s);
	});

	route('GET', '/api/inbox', true, ({ uid }) => json(200, inbox(uid)));
	route('POST', '/api/inbox/dismiss', true, ({ uid, body }) => {
		const bad = () => fail(400, 'invalid', 'Only failed runs and routine results can be dismissed.');
		let ids = Array.isArray(body.ids) ? body.ids.map(String) : [];
		if (body.kind === 'failed_run' || body.kind === 'routine_result')
			ids = inbox(uid).items.filter((i) => i.kind === body.kind).flatMap((i) => i.ids ?? []);
		else if (body.kind) return bad();
		if (ids.some((id) => !/^(failed|result):/.test(id))) return bad();
		for (const id of ids) dismissedOf(uid).add(id);
		return json(200, { dismissed: ids.length });
	});

	// the Phase 1 mock may register its own bots list: only fill in when nobody has
	if (!routes.some((r) => r.method === 'GET' && r.re.source === '^/api/bots$'))
		route('GET', '/api/bots', true, () => json(200, { bots: MOCK_BOARD_BOTS, folders: [] }));

	if (typeof window !== 'undefined')
		(window as unknown as { __synusBoardMock: unknown }).__synusBoardMock = {
			/** the brief has nothing to say (quiet) or the seeded content (false) */
			setBriefQuiet(v: boolean) {
				try {
					if (v) localStorage.setItem(QUIET_KEY, '1');
					else localStorage.removeItem(QUIET_KEY);
				} catch {
					/* storage blocked */
				}
			}
		};
}
