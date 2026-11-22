// Mock (VITE_MOCK=1) for docs/autonomy-contract.md section 4.2: missions (agents that keep working
// on a chat's goal in cycles), per-chat settings (Bypass), seen marks, the digest and unread counts.
// A mission cycle runs every ~8 s here (the hub waits 2 to 30 minutes): it is a task titled
// "Mission · cycle N" that does a step or two and posts a short report. A goal that mentions
// email/Gmail blocks on cycle 2 ("Connect Gmail") so the blocked card can be demoed.
// Test hook: window.__synusMockMissions (missions(), settings(), cycleNow(threadId)).
import type { DigestItem, DigestNeed, FileInfo, Message, Mission, SyncKind, Task, Thread } from '../types';

type Body = Record<string, any>;
type Handler = (a: { uid: string; body: Body; m: RegExpMatchArray; q: URLSearchParams }) => Promise<Response> | Response;
type Owned<T> = T & { user_id: string };
/** "day" (UTC date) resets cycles_today, like the hub's Mission.Day */
export type MockMission = Owned<Mission> & { day?: string };

export interface MissionsMockStore {
	missions: Record<string, MockMission>;
	threadSettings: Record<string, { bypass: boolean; updated_at: number }>;
	/** "uid/threadId" -> last seen sync seq */
	seen: Record<string, number>;
	/** task id -> sync seq of the task_update that finished it */
	finishSeq: Record<string, number>;
}

export interface MissionsMockCtx {
	route(method: string, path: string, h: Handler): void;
	json(status: number, body?: unknown): Response;
	fail(status: number, code: string, message: string): Response;
	emit(uid: string, kind: SyncKind, payload: unknown, threadId?: string): void;
	save(): void;
	store(): MissionsMockStore;
	threads(): Owned<Thread>[];
	tasks(): Owned<Task>[];
	messages(): Owned<Message>[];
	files(): Owned<FileInfo>[];
	/** open approvals / questions of a thread's tasks (the mock's task gates) */
	pending(uid: string, threadId: string): DigestNeed[];
}

/** the wait between mission cycles in the mock (the hub uses 2 min * 2^idle, at most 30 min) */
export const MOCK_CYCLE_MS = 8000;
const DEFAULT_CAP = 200;
const OPEN = ['queued', 'running', 'waiting'];
const FINAL = ['done', 'failed', 'stopped'];
const rid = (p: string) => `${p}_${Math.random().toString(36).slice(2, 10)}`;
const sleep = (n: number) => new Promise<void>((r) => setTimeout(r, n));
const day = (t = Date.now()) => new Date(t).toISOString().slice(0, 10);
const k = (uid: string, threadId: string) => `${uid}/${threadId}`;

/** what one cycle does: a step and the report line it ends with */
const WORK: { title: string; tool: string; detail: string; result: string; report: string }[] = [
	{ title: 'Reviewing what is left', tool: 'read_file', detail: 'TRACKER.md', result: '7 open items, 3 done', report: 'Went through the tracker and picked the next 3 items.' },
	{ title: 'Doing the next batch', tool: 'terminal', detail: '$ python work.py --batch next', result: 'batch finished: 12 items, 0 errors', report: 'Finished a batch of 12 items with no errors.' },
	{ title: 'Checking the results', tool: 'web_fetch', detail: 'GET https://example.com/status', result: '200 OK, all checks green', report: 'Checked the live results: everything looks right.' },
	{ title: 'Fixing what broke', tool: 'patch', detail: 'src/config.yaml (2 lines)', result: 'patched, tests pass', report: 'Fixed 2 small problems I found and re-ran the tests.' },
	{ title: 'Writing notes', tool: 'write_file', detail: 'TRACKER.md', result: 'tracker updated', report: 'Updated the tracker with what is done and what is next.' }
];

export function registerMissionsMock(ctx: MissionsMockCtx) {
	const { route, json, fail, emit } = ctx;
	const st = () => ctx.store();
	const thread = (uid: string, id: string) => ctx.threads().find((t) => t.id === id && t.user_id === uid);
	const pub = (m: MockMission): Mission => {
		const { user_id: _u, day: _d, ...rest } = m;
		return { ...rest, needs: [...rest.needs] };
	};
	const busy = (uid: string, threadId: string) => ctx.tasks().some((t) => t.user_id === uid && t.thread_id === threadId && OPEN.includes(t.status));
	const changed = (m: MockMission) => {
		m.updated_at = Date.now();
		ctx.save();
		emit(m.user_id, 'mission_updated', { thread_id: m.thread_id, mission: pub(m) }, m.thread_id);
	};
	/** cycles run by the scheduler right now (one per mission) */
	const running = new Set<string>();

	/** start or update a mission (PUT, or a message sent with keep_working) */
	function put(uid: string, threadId: string, b: { goal?: string; state: Mission['state']; daily_cap?: number }, startNow: boolean): MockMission {
		const now = Date.now();
		let m = st().missions[k(uid, threadId)];
		if (!m) {
			m = {
				user_id: uid, thread_id: threadId, goal: '', state: 'paused', cycle: 0, cycles_today: 0, daily_cap: DEFAULT_CAP,
				next_wake_at: 0, idle: 0, last_report: '', needs: [], created_at: now, updated_at: now
			};
			st().missions[k(uid, threadId)] = m;
		}
		if (b.goal?.trim()) m.goal = b.goal.trim().slice(0, 8000);
		if (b.daily_cap) m.daily_cap = b.daily_cap;
		m.state = b.state;
		if (b.state === 'active') {
			m.needs = [];
			m.idle = 0;
			m.next_wake_at = startNow && !busy(uid, threadId) ? now : now + MOCK_CYCLE_MS;
		} else m.next_wake_at = 0;
		changed(m);
		return m;
	}

	/** a message sent with keep_working: the mission's goal is the message (its own task runs now) */
	function keep(uid: string, threadId: string, goal: string): Mission {
		return pub(put(uid, threadId, { goal, state: 'active' }, false));
	}

	async function cycle(m: MockMission) {
		const key = k(m.user_id, m.thread_id);
		if (running.has(key)) return;
		running.add(key);
		try {
			const t = thread(m.user_id, m.thread_id);
			if (!t) {
				delete st().missions[key];
				return;
			}
			if (m.day !== day()) {
				m.day = day();
				m.cycles_today = 0;
			}
			m.cycle += 1;
			m.cycles_today += 1;
			const uid = m.user_id;
			const tid = m.thread_id;
			const task: Owned<Task> = {
				id: rid('tsk'), user_id: uid, thread_id: tid, node_id: t.node_id || 'mock', title: `Mission · cycle ${m.cycle}`,
				status: 'running', mode: 'fast', model: 'mock-model', started_at: Date.now(), finished_at: null, steps_done: 0
			};
			ctx.tasks().push(task);
			const strip = (x: Owned<Task>): Task => {
				const { user_id: _u, ...rest } = x;
				return rest;
			};
			emit(uid, 'task_update', strip(task), tid);
			const w = WORK[(m.cycle - 1) % WORK.length]!;
			const blocks = m.cycle >= 2 && /e-?mail|gmail/i.test(m.goal) && !m.needs.length;
			const step = { task_id: task.id, step_id: 'm1', title: w.title, tool: w.tool, detail: w.detail };
			emit(uid, 'step', { ...step, state: 'running', elapsed_ms: 0 }, tid);
			await sleep(1800);
			const stopped = () => task.status !== 'running' || st().missions[key]?.state !== 'active';
			if (stopped()) {
				if (task.status === 'running') {
					Object.assign(task, { status: 'stopped', finished_at: Date.now() });
					emit(uid, 'task_update', strip(task), tid);
				}
				return;
			}
			task.steps_done = 1;
			emit(uid, 'step', { ...step, state: 'done', result: w.result, elapsed_ms: 1800 }, tid);
			const report = blocks
				? 'I need access to Gmail to go on: connect it in Settings → Connectors, then press Resume.'
				: `Cycle ${m.cycle}: ${w.report} Next: ${WORK[m.cycle % WORK.length]!.title.toLowerCase()}.`;
			const mid = rid('msg');
			const words = report.match(/\S+\s*/g) ?? [report];
			for (let i = 0; i < words.length; i += 3) {
				await sleep(40);
				emit(uid, 'delta', { task_id: task.id, message_id: mid, text: words.slice(i, i + 3).join('') }, tid);
			}
			const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: report, task_id: task.id, created_at: Date.now() };
			ctx.messages().push(msg);
			const { user_id: _u, ...pm } = msg;
			emit(uid, 'message', pm, tid);
			Object.assign(task, { status: 'done', finished_at: Date.now() });
			t.updated_at = Date.now();
			emit(uid, 'task_update', strip(task), tid);
			// like the hub's TaskFinished path: apply the report
			const cur = st().missions[key];
			if (!cur || cur.state !== 'active') return;
			cur.idle = report && report !== cur.last_report ? 0 : cur.idle + 1;
			cur.last_report = report.slice(0, 4000);
			if (blocks) {
				cur.state = 'blocked';
				cur.needs = ['Connect Gmail'];
				cur.next_wake_at = 0;
			} else cur.next_wake_at = Date.now() + MOCK_CYCLE_MS;
			changed(cur);
		} finally {
			running.delete(key);
		}
	}

	/** the scheduler: every second, run the missions that are due (like the hub's 20 s tick) */
	function tick() {
		const now = Date.now();
		for (const m of Object.values(st().missions)) {
			if (m.state !== 'active' || !m.next_wake_at || m.next_wake_at > now) continue;
			if (busy(m.user_id, m.thread_id)) continue; // a user message is running: try next tick
			if (m.day === day() && m.cycles_today >= m.daily_cap) continue; // daily cap: wait for tomorrow
			void cycle(m);
		}
	}
	if (typeof window !== 'undefined') setInterval(tick, 1000);

	const threadOr404 = (uid: string, id: string) => thread(uid, id) ?? null;

	route('GET', '/api/threads/([^/]+)/mission', ({ uid, m }) => {
		const id = decodeURIComponent(m[1]!);
		if (!threadOr404(uid, id)) return fail(404, 'not_found', 'Chat not found.');
		const ms = st().missions[k(uid, id)];
		return json(200, { mission: ms ? pub(ms) : null });
	});
	route('PUT', '/api/threads/([^/]+)/mission', ({ uid, body, m }) => {
		const id = decodeURIComponent(m[1]!);
		if (!threadOr404(uid, id)) return fail(404, 'not_found', 'Chat not found.');
		const state = body.state;
		if (state !== 'active' && state !== 'paused' && state !== 'done') return fail(400, 'invalid_state', 'state must be active, paused or done.');
		const goal = typeof body.goal === 'string' ? body.goal.trim() : '';
		if ([...goal].length > 8000) return fail(400, 'invalid_goal', 'The goal can be up to 8000 characters.');
		const cur = st().missions[k(uid, id)];
		if (!cur && !goal) return fail(400, 'invalid_goal', 'Say what the agent should keep working on.');
		if (body.daily_cap != null && (!Number.isInteger(body.daily_cap) || body.daily_cap < 1 || body.daily_cap > 1000))
			return fail(400, 'invalid_daily_cap', 'The daily limit must be 1 to 1000 cycles.');
		return json(200, { mission: pub(put(uid, id, { goal, state, daily_cap: body.daily_cap }, true)) });
	});

	route('GET', '/api/threads/([^/]+)/settings', ({ uid, m }) => {
		const id = decodeURIComponent(m[1]!);
		if (!threadOr404(uid, id)) return fail(404, 'not_found', 'Chat not found.');
		return json(200, { settings: { bypass: !!st().threadSettings[k(uid, id)]?.bypass } });
	});
	route('PUT', '/api/threads/([^/]+)/settings', ({ uid, body, m }) => {
		const id = decodeURIComponent(m[1]!);
		if (!threadOr404(uid, id)) return fail(404, 'not_found', 'Chat not found.');
		if (typeof body.bypass !== 'boolean') return fail(400, 'invalid_request', 'bypass must be true or false.');
		st().threadSettings[k(uid, id)] = { bypass: body.bypass, updated_at: Date.now() };
		ctx.save();
		return json(200, { settings: { bypass: body.bypass } });
	});

	route('PUT', '/api/threads/([^/]+)/seen', ({ uid, body, m }) => {
		const id = decodeURIComponent(m[1]!);
		if (!threadOr404(uid, id)) return fail(404, 'not_found', 'Chat not found.');
		const seq = Number(body.seq);
		if (!Number.isFinite(seq) || seq < 0) return fail(400, 'invalid_request', 'seq must be a number.');
		// only moves forward
		st().seen[k(uid, id)] = Math.max(st().seen[k(uid, id)] ?? 0, Math.floor(seq));
		ctx.save();
		return json(204);
	});

	const finishedAfter = (uid: string, threadId: string, since: number) =>
		ctx
			.tasks()
			.filter((t) => t.user_id === uid && t.thread_id === threadId && FINAL.includes(t.status) && (st().finishSeq[t.id] ?? 0) > since);

	route('GET', '/api/threads/([^/]+)/digest', ({ uid, m, q }) => {
		const id = decodeURIComponent(m[1]!);
		if (!threadOr404(uid, id)) return fail(404, 'not_found', 'Chat not found.');
		// like the hub: missing or 0 means "since the user last looked"; newest first
		const since = Math.max(0, Number(q.get('since')) || 0) || (st().seen[k(uid, id)] ?? 0);
		const items: DigestItem[] = finishedAfter(uid, id, since)
			.sort((a, b) => Number(b.finished_at ?? 0) - Number(a.finished_at ?? 0))
			.slice(0, 50)
			.map((t) => {
				const reply = [...ctx.messages()].reverse().find((x) => x.task_id === t.id && x.role === 'assistant');
				const text = reply?.content ?? t.error ?? '';
				return {
					task_id: t.id,
					title: t.title,
					status: t.status,
					summary: text.length > 600 ? `${text.slice(0, 597)}...` : text,
					finished_at: t.finished_at ?? null,
					files: ctx.files().filter((f) => f.user_id === uid && f.task_id === t.id).map((f) => ({ id: f.id, name: f.name }))
				};
			});
		const ms = st().missions[k(uid, id)];
		const needs: DigestNeed[] = [...ctx.pending(uid, id)];
		if (ms?.state === 'blocked')
			needs.push({ task_id: '', kind: 'mission_blocked', text: ms.needs.length ? `The mission needs: ${ms.needs.join(', ')}.` : 'The mission is waiting for you.' });
		return json(200, { since, items, needs_you: needs, mission: ms ? pub(ms) : null });
	});

	route('GET', '/api/unread', ({ uid }) => {
		const threads: Record<string, number> = {};
		for (const t of ctx.threads()) {
			if (t.user_id !== uid) continue;
			const n = finishedAfter(uid, t.id, st().seen[k(uid, t.id)] ?? 0).length;
			if (n) threads[t.id] = n;
		}
		return json(200, { threads });
	});

	const api = {
		keep,
		/** Bypass is on for this chat */
		bypass: (uid: string, threadId: string) => !!st().threadSettings[k(uid, threadId)]?.bypass,
		/** save the chat's Bypass (a message sent with bypass, like the hub) */
		setBypass: (uid: string, threadId: string, on: boolean) => {
			st().threadSettings[k(uid, threadId)] = { bypass: on, updated_at: Date.now() };
			ctx.save();
		},
		/** run the next cycle of a chat's mission now (tests) */
		cycleNow: (uid: string, threadId: string) => {
			const ms = st().missions[k(uid, threadId)];
			if (ms && ms.state === 'active') void cycle(ms);
		}
	};
	if (typeof window !== 'undefined')
		(window as unknown as { __synusMockMissions: unknown }).__synusMockMissions = {
			missions: () => Object.values(st().missions).map(pub),
			settings: () => ({ ...st().threadSettings }),
			cycleNow: (threadId: string) => {
				const ms = Object.values(st().missions).find((x) => x.thread_id === threadId);
				if (ms && ms.state === 'active') void cycle(ms);
			}
		};
	return api;
}
