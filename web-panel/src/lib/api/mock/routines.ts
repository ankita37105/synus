// Mock (VITE_MOCK=1) for the Phase 2 routines API: routines per bot, test runs, webhook triggers
// (the token is shown once, only a short hint is kept), usage days, "move to routine" for a
// server cron job, and the system lines a bot DM gets (meta.type routine_created / routine_ran).
// The mock has no bots yet (the bot-first shell adds them), so every seeded routine belongs to the
// default bot MOCK_BOT_ID. Test hooks: window.__synusMock.botMakesRoutine(), .routines().
import type { Message, Thread } from '../types';
import type { WireRoutine, WireRoutineRun, WireTrigger } from '../routines';
import { S, save, rid, emit, json, fail, strip, mine } from './state';
import { route } from './router';

/** the one bot the mock knows (the default bot of every account) */
export const MOCK_BOT_ID = 'bot_main';

type Owned<T> = T & { user_id: string };
export type MockRoutine = Owned<WireRoutine>;
export type MockRun = Owned<WireRoutineRun>;
export type MockTrigger = Owned<WireTrigger> & { token: string; secret?: string };
export interface RoutinesMockStore {
	routines: MockRoutine[];
	runs: MockRun[];
	triggers: MockTrigger[];
	/** users whose default bot got its seed routines */
	seeded: Record<string, true>;
	/** "uid/botId" -> the bot's DM thread id (created when the first routine line is posted) */
	dm: Record<string, string>;
}
export const emptyRoutinesStore = (): RoutinesMockStore => ({ routines: [], runs: [], triggers: [], seeded: {}, dm: {} });
const st = (): RoutinesMockStore => (S.routinesMock ??= emptyRoutinesStore());

const H = 3_600_000;
const iso = (t: number) => new Date(t).toISOString();
const MAX_NAME = 80;
const MAX_INSTR = 8000;
const CRON5 = /^\S+(\s+\S+){4}$/;

function seed(uid: string) {
	const s = st();
	if (s.seeded[uid]) return;
	s.seeded[uid] = true;
	const t = Date.now();
	const mk = (r: Partial<MockRoutine> & { id: string; name: string; instruction: string }): MockRoutine => ({
		user_id: uid,
		bot_id: MOCK_BOT_ID,
		schedules: [{ cron: '0 9 * * 1-5', tz: 'UTC' }],
		enabled: true,
		created_by: 'user',
		next_run_at: iso(t + 5 * H),
		last_run_at: iso(t - 19 * H),
		thread_id: rid('thr'),
		created_at: iso(t - 9 * 86_400_000),
		updated_at: iso(t - 86_400_000),
		...r
	});
	s.routines.push(
		mk({
			id: 'rtn_inbox',
			name: 'Morning inbox check',
			instruction: 'Read new mail since yesterday. Post a short list of anything that needs a reply today. Stay quiet if nothing does.'
		}),
		mk({
			id: 'rtn_uptime',
			name: 'Site uptime watch',
			instruction: 'Open the site and the docs. If either is down or slow, tell me.',
			schedules: [{ cron: '15 */4 * * *', tz: 'UTC' }],
			next_run_at: iso(t + 2 * H),
			last_run_at: iso(t - 2 * H)
		}),
		mk({
			id: 'rtn_spend',
			name: 'Weekly spend review',
			instruction: 'Sum last week spend in the cloud. Only post if it doubled or dropped to zero.',
			schedules: [{ cron: '0 10 * * 5', tz: 'UTC' }],
			enabled: false,
			next_run_at: null,
			last_run_at: null
		})
	);
	const run = (
		routine_id: string,
		ago: number,
		outcome: NonNullable<WireRoutineRun['outcome']>,
		summary = '',
		kind: WireRoutineRun['kind'] = 'scheduled'
	): MockRun => ({
		user_id: uid,
		id: rid('run'),
		routine_id,
		kind,
		state: 'done',
		outcome,
		summary,
		started_at: iso(t - ago),
		finished_at: iso(t - ago + 40_000)
	});
	s.runs.push(
		run('rtn_inbox', 19 * H, 'posted', 'Three emails need a reply: the lease renewal, an invoice question, and the dentist.'),
		run('rtn_inbox', 43 * H, 'quiet', 'Nothing needed a reply.'),
		run('rtn_inbox', 67 * H, 'failed', 'Mail login expired. Open the vault to sign in again.'),
		run('rtn_uptime', 2 * H, 'quiet'),
		run('rtn_uptime', 6 * H, 'quiet')
	);
	save();
}

const routineOut = (r: MockRoutine, withRuns = false): WireRoutine => {
	const out = strip(r) as WireRoutine;
	if (withRuns)
		out.runs = st()
			.runs.filter((x) => x.routine_id === r.id)
			.sort((a, b) => Date.parse(String(b.started_at)) - Date.parse(String(a.started_at)))
			.slice(0, 20)
			.map((x) => strip(x) as WireRoutineRun);
	return out;
};
const triggerOut = (t: MockTrigger): WireTrigger => {
	const { user_id: _u, token: _t, secret, ...rest } = t;
	return { ...rest, has_secret: !!secret };
};

/** the bot's DM thread, created on first use (no sidebar noise until a routine actually posts) */
function dmThread(uid: string, botId: string): Owned<Thread> {
	const s = st();
	const key = `${uid}/${botId}`;
	let t = S.threads.find((x) => x.id === s.dm[key] && x.user_id === uid);
	if (!t) {
		const now = Date.now();
		t = {
			id: rid('thr'),
			user_id: uid,
			title: S.agents[uid]?.name || 'Synus',
			node_id: null,
			project_id: null,
			created_at: now,
			updated_at: now
		};
		S.threads.push(t);
		s.dm[key] = t.id;
		save();
	}
	return t;
}

function post(uid: string, threadId: string, m: Omit<Message, 'id' | 'thread_id' | 'created_at'>) {
	const msg: Owned<Message> = { id: rid('msg'), user_id: uid, thread_id: threadId, created_at: Date.now(), ...m };
	S.messages.push(msg);
	const th = S.threads.find((x) => x.id === threadId);
	if (th) th.updated_at = Date.now();
	save();
	emit(uid, 'message', strip(msg), threadId);
	return msg;
}

/** system line "Created routine <name>" + meta, as the hub posts it when a bot makes a routine */
function postCreated(uid: string, r: MockRoutine) {
	const dm = dmThread(uid, r.bot_id);
	post(uid, dm.id, {
		role: 'system',
		content: `Created routine “${r.name}”`,
		meta: { type: 'routine_created', routine_id: r.id, routine_name: r.name, bot_id: r.bot_id, created_by: r.created_by, enabled: r.enabled }
	});
}

const SUMMARIES = [
	'Checked everything: two things need a look. The backup is 3 days old, and one site answered slowly (2.1 s).',
	'All good except one item: an invoice from Priya is waiting for a reply.'
];

/** a test (or trigger) run: running for a moment, then posts into the bot DM like the hub does */
function startRun(uid: string, r: MockRoutine, kind: 'test' | 'trigger', triggerId?: string): MockRun {
	const run: MockRun = {
		user_id: uid,
		id: rid('run'),
		routine_id: r.id,
		kind,
		state: 'running',
		outcome: '',
		summary: '',
		task_id: rid('tsk'),
		thread_id: r.thread_id ?? '',
		started_at: iso(Date.now()),
		...(triggerId ? { trigger_id: triggerId } : {})
	};
	st().runs.push(run);
	r.last_run_at = run.started_at ?? null;
	save();
	emit(uid, 'routine_run', { run: strip(run) });
	setTimeout(() => {
		const summary = SUMMARIES[(st().runs.length + r.name.length) % SUMMARIES.length]!;
		run.state = 'done';
		run.outcome = 'posted';
		run.summary = summary;
		run.finished_at = iso(Date.now());
		save();
		const dm = dmThread(uid, r.bot_id);
		post(uid, dm.id, {
			role: 'system',
			content: `Routine ran · ${r.name}`,
			meta: { type: 'routine_ran', routine_id: r.id, routine_name: r.name, bot_id: r.bot_id, run_id: run.id, run_kind: kind, outcome: 'posted' }
		});
		post(uid, dm.id, { role: 'assistant', content: summary });
		emit(uid, 'routine_run', { run: strip(run) });
		emit(uid, 'routine_updated', { routine: routineOut(r) });
	}, 700);
	return run;
}

function validate(body: Record<string, any>, full: boolean): string | null {
	if (full || body.name !== undefined) {
		const n = String(body.name ?? '').trim();
		if (!n) return 'Give the routine a name.';
		if (n.length > MAX_NAME) return `Keep the name under ${MAX_NAME} characters.`;
	}
	if (full || body.instruction !== undefined) {
		const i = String(body.instruction ?? '').trim();
		if (!i) return 'Say what the bot should do each time.';
		if (i.length > MAX_INSTR) return `Keep the instruction under ${MAX_INSTR} characters.`;
	}
	if (full || body.schedules !== undefined) {
		const list = body.schedules;
		if (!Array.isArray(list) || list.length === 0) return 'Add at least one time to run.';
		if (list.length > 8) return 'At most 8 schedules per routine.';
		for (const s of list) if (!s || typeof s.cron !== 'string' || !CRON5.test(s.cron.trim())) return 'A schedule is not a valid 5-field cron.';
	}
	return null;
}

const owned = (uid: string, id: string) => st().routines.find((x) => x.id === id && x.user_id === uid);
const nextAt = (enabled: boolean) => (enabled ? iso(Date.now() + 3 * H) : null);
type Sched = { cron: string; tz?: string };
const cleanSchedules = (list: Sched[]): Sched[] => list.map((s) => ({ cron: s.cron.trim(), ...(s.tz ? { tz: s.tz } : {}) }));

function usageDays(n: number) {
	const days = [];
	const base = [820, 1240, 960, 1430, 1180, 1510, 1300, 900, 1100, 1250];
	for (let i = n - 1; i >= 0; i--) {
		const requests = base[i % base.length]! / 6;
		days.push({
			day: new Date(Date.now() - i * 86_400_000).toISOString().slice(0, 10),
			requests: Math.round(requests),
			tokens_in: Math.round(requests * 190),
			tokens_out: Math.round(requests * 60)
		});
	}
	return days;
}

/** GET/POST /api/bots/{id}/routines, /api/routines/*, triggers, usage, move-to-routine */
export function registerRoutinesMock() {
	route('GET', '/api/bots/([^/]+)/routines', true, ({ uid, m }) => {
		if (m[1] === MOCK_BOT_ID) seed(uid);
		return json(200, { routines: mine(st().routines, uid).filter((r) => r.bot_id === m[1]).map((r) => routineOut(r)) });
	});
	route('GET', '/api/routines', true, ({ uid, q }) => {
		seed(uid);
		const bot = q.get('bot');
		return json(200, { routines: mine(st().routines, uid).filter((r) => !bot || r.bot_id === bot).map((r) => routineOut(r)) });
	});
	route('POST', '/api/bots/([^/]+)/routines', true, ({ uid, m, body }) => {
		const bad = validate(body, true);
		if (bad) return fail(400, 'invalid_routine', bad);
		const now = Date.now();
		const enabled = body.enabled !== false;
		const r: MockRoutine = {
			user_id: uid,
			id: rid('rtn'),
			bot_id: m[1]!,
			name: String(body.name).trim(),
			instruction: String(body.instruction).trim(),
			schedules: cleanSchedules(body.schedules),
			enabled,
			created_by: 'user',
			next_run_at: nextAt(enabled),
			last_run_at: null,
			thread_id: '',
			created_at: iso(now),
			updated_at: iso(now),
			quiet: body.quiet !== false
		};
		st().routines.push(r);
		save();
		emit(uid, 'routine_updated', { routine: routineOut(r) });
		return json(201, routineOut(r));
	});
	route('GET', '/api/routines/([^/]+)', true, ({ uid, m }) => {
		const r = owned(uid, m[1]!);
		return r ? json(200, routineOut(r, true)) : fail(404, 'not_found', 'Routine not found.');
	});
	route('PATCH', '/api/routines/([^/]+)', true, ({ uid, m, body }) => {
		const r = owned(uid, m[1]!);
		if (!r) return fail(404, 'not_found', 'Routine not found.');
		const bad = validate(body, false);
		if (bad) return fail(400, 'invalid_routine', bad);
		if (body.name !== undefined) r.name = String(body.name).trim();
		if (body.instruction !== undefined) r.instruction = String(body.instruction).trim();
		if (body.schedules !== undefined) r.schedules = cleanSchedules(body.schedules);
		if (typeof body.enabled === 'boolean') r.enabled = body.enabled;
		if (typeof body.quiet === 'boolean') r.quiet = body.quiet;
		r.next_run_at = nextAt(r.enabled && (r.schedules?.length ?? 0) > 0);
		r.updated_at = iso(Date.now());
		save();
		emit(uid, 'routine_updated', { routine: routineOut(r) });
		return json(200, routineOut(r, true));
	});
	route('DELETE', '/api/routines/([^/]+)', true, ({ uid, m }) => {
		const r = owned(uid, m[1]!);
		if (!r) return fail(404, 'not_found', 'Routine not found.');
		const s = st();
		s.routines = s.routines.filter((x) => x.id !== r.id);
		s.runs = s.runs.filter((x) => x.routine_id !== r.id);
		s.triggers = s.triggers.filter((x) => x.routine_id !== r.id);
		save();
		emit(uid, 'routine_deleted', { id: r.id });
		return json(204);
	});
	route('POST', '/api/routines/([^/]+)/test', true, ({ uid, m }) => {
		const r = owned(uid, m[1]!);
		if (!r) return fail(404, 'not_found', 'Routine not found.');
		return json(202, { run: strip(startRun(uid, r, 'test')) });
	});
	route('GET', '/api/routines/([^/]+)/runs', true, ({ uid, m, q }) => {
		const r = owned(uid, m[1]!);
		if (!r) return fail(404, 'not_found', 'Routine not found.');
		const limit = Math.max(1, Math.min(100, Number(q.get('limit')) || 20));
		const runs = st()
			.runs.filter((x) => x.routine_id === r.id)
			.sort((a, b) => Date.parse(String(b.started_at)) - Date.parse(String(a.started_at)))
			.slice(0, limit)
			.map((x) => strip(x));
		return json(200, { runs });
	});

	// ---- webhook triggers ----
	route('GET', '/api/routines/([^/]+)/triggers', true, ({ uid, m }) => {
		const r = owned(uid, m[1]!);
		if (!r) return fail(404, 'not_found', 'Routine not found.');
		return json(200, { triggers: st().triggers.filter((t) => t.routine_id === r.id).map(triggerOut) });
	});
	route('POST', '/api/routines/([^/]+)/triggers', true, ({ uid, m, body }) => {
		const r = owned(uid, m[1]!);
		if (!r) return fail(404, 'not_found', 'Routine not found.');
		const name = String(body.name ?? '').trim();
		if (!name) return fail(400, 'invalid_trigger', 'Give the trigger a name.');
		const perHour = body.per_hour === undefined ? 30 : Number(body.per_hour);
		if (!Number.isInteger(perHour) || perHour < 1 || perHour > 600)
			return fail(400, 'invalid_trigger', 'Runs per hour must be between 1 and 600.');
		const token = `${rid('whk')}${Math.random().toString(36).slice(2, 12)}${Math.random().toString(36).slice(2, 12)}`;
		const t: MockTrigger = {
			user_id: uid,
			id: rid('trg'),
			routine_id: r.id,
			kind: 'webhook',
			name,
			token_hint: token.slice(-4),
			enabled: true,
			per_hour: perHour,
			last_fired_at: null,
			created_at: iso(Date.now()),
			token,
			...(body.secret ? { secret: String(body.secret) } : {})
		};
		st().triggers.push(t);
		save();
		return json(201, { trigger: triggerOut(t), token, url: `${location.origin}/hooks/${token}` });
	});
	route('PATCH', '/api/triggers/([^/]+)', true, ({ uid, m, body }) => {
		const t = mine(st().triggers, uid).find((x) => x.id === m[1]);
		if (!t) return fail(404, 'not_found', 'Trigger not found.');
		if (typeof body.name === 'string' && body.name.trim()) t.name = body.name.trim();
		if (typeof body.enabled === 'boolean') t.enabled = body.enabled;
		if (body.per_hour !== undefined) {
			const n = Number(body.per_hour);
			if (!Number.isInteger(n) || n < 1 || n > 600) return fail(400, 'invalid_per_hour', 'per_hour must be 1-600');
			t.per_hour = n;
		}
		if (typeof body.secret === 'string') {
			if (body.secret) t.secret = body.secret;
			else delete t.secret;
		}
		save();
		return json(200, { trigger: triggerOut(t) });
	});
	route('DELETE', '/api/triggers/([^/]+)', true, ({ uid, m }) => {
		const t = mine(st().triggers, uid).find((x) => x.id === m[1]);
		if (!t) return fail(404, 'not_found', 'Trigger not found.');
		st().triggers = st().triggers.filter((x) => x.id !== t.id);
		save();
		return json(204);
	});
	route('GET', '/api/triggers/([^/]+)/events', true, ({ uid, m }) => {
		const t = mine(st().triggers, uid).find((x) => x.id === m[1]);
		return t ? json(200, { events: [] }) : fail(404, 'not_found', 'Trigger not found.');
	});

	// ---- server cron job -> routine ----
	route('POST', '/api/nodes/([^/]+)/schedules/([^/]+)/move-to-routine', true, ({ uid, m, body }) => {
		const n = S.nodes.find((x) => x.id === m[1] && x.user_id === uid);
		const job = S.nodeAgents[m[1]!]?.jobs.find((j) => j.id === m[2]);
		if (!n || !job) return fail(404, 'not_found', 'That job was not found.');
		const sch = job.schedule;
		const expr = typeof sch === 'string' ? sch : (sch.expr ?? '');
		const cron = CRON5.test(expr.trim()) ? expr.trim() : '0 * * * *';
		const now = Date.now();
		const r: MockRoutine = {
			user_id: uid,
			id: rid('rtn'),
			bot_id: String(body.bot_id || MOCK_BOT_ID),
			name: job.name,
			instruction: job.prompt,
			schedules: [{ cron, tz: 'UTC' }],
			enabled: job.enabled,
			created_by: 'user',
			next_run_at: nextAt(job.enabled),
			last_run_at: null,
			thread_id: '',
			legacy_job_id: job.id,
			created_at: iso(now),
			updated_at: iso(now)
		};
		st().routines.push(r);
		// the node job is switched off, like the hub does through the existing frame
		job.enabled = false;
		job.state = 'paused';
		job.next_run_at = null;
		save();
		emit(uid, 'routine_updated', { routine: routineOut(r) });
		return json(201, routineOut(r));
	});

	// ---- usage chip ----
	route('GET', '/api/bots/([^/]+)/usage', true, ({ m, q }) => {
		const n = Math.max(1, Math.min(90, Number(q.get('days')) || 7));
		const days = m[1] === MOCK_BOT_ID ? usageDays(n) : [];
		const total = days.reduce(
			(a, d) => ({ requests: a.requests + d.requests, tokens_in: a.tokens_in + d.tokens_in, tokens_out: a.tokens_out + d.tokens_out }),
			{ requests: 0, tokens_in: 0, tokens_out: 0 }
		);
		return json(200, { days, total });
	});
}

/** test hook: the default bot makes a routine (disabled, with the "Created routine" system line in its DM) */
export function botMakesRoutine(uid: string, name = 'Overnight PR check'): { routine: MockRoutine; threadId: string } {
	seed(uid);
	const now = Date.now();
	const r: MockRoutine = {
		user_id: uid,
		id: rid('rtn'),
		bot_id: MOCK_BOT_ID,
		name,
		instruction: 'Look at open pull requests overnight and post a summary of anything blocked.',
		schedules: [{ cron: '0 7 * * *', tz: 'UTC' }],
		enabled: false,
		created_by: 'bot',
		next_run_at: null,
		last_run_at: null,
		thread_id: '',
		created_at: iso(now),
		updated_at: iso(now)
	};
	st().routines.push(r);
	save();
	postCreated(uid, r);
	emit(uid, 'routine_updated', { routine: routineOut(r) });
	return { routine: r, threadId: dmThread(uid, r.bot_id).id };
}

export const routinesSnapshot = () => st().routines.map((r) => ({ id: r.id, name: r.name, enabled: r.enabled, created_by: r.created_by }));
