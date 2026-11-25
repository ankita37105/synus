// Routines and webhook triggers: wire (snake_case) shapes of the hub API and the mappers to the
// UI types in $lib/bots/types.ts. Pure functions (no fetch), so they are unit tested.
// Contract: the Phase 2 design note (HTTP section) and docs/SYNUS-API.md.
import type {
	BotUsage,
	NewTrigger,
	Routine,
	RoutineRun,
	RoutineSchedule,
	RoutineTrigger
} from '$lib/bots/types';

export interface WireRoutineRun {
	id: string;
	routine_id: string;
	kind?: 'scheduled' | 'test' | 'trigger';
	state?: 'running' | 'done';
	/** "" while running */
	outcome?: '' | 'quiet' | 'posted' | 'failed' | 'skipped';
	summary?: string;
	task_id?: string;
	thread_id?: string;
	trigger_id?: string;
	started_at?: string | number | null;
	finished_at?: string | number | null;
}

export interface WireTrigger {
	id: string;
	routine_id: string;
	kind?: 'webhook';
	name?: string;
	token_hint?: string;
	has_secret?: boolean;
	enabled?: boolean;
	per_hour?: number;
	last_fired_at?: string | number | null;
	created_at?: string | number | null;
}

export interface WireRoutine {
	id: string;
	bot_id: string;
	name: string;
	instruction: string;
	schedules?: { cron: string; tz?: string }[] | null;
	enabled: boolean;
	created_by?: 'user' | 'bot';
	next_run_at?: string | number | null;
	last_run_at?: string | number | null;
	thread_id?: string;
	legacy_job_id?: string;
	/** not part of the Phase 2 contract yet; read and sent only when the hub has it */
	quiet?: boolean;
	created_at?: string | number | null;
	updated_at?: string | number | null;
	/** GET one: the last 20 runs */
	runs?: WireRoutineRun[];
	triggers?: WireTrigger[];
}

export interface WireUsage {
	days?: { day: string; requests?: number; tokens_in?: number; tokens_out?: number }[];
	total?: { requests?: number; tokens_in?: number; tokens_out?: number };
}

/** body of POST /api/bots/{id}/routines and PATCH /api/routines/{id} */
export interface RoutineBody {
	name?: string;
	instruction?: string;
	schedules?: RoutineSchedule[];
	enabled?: boolean;
	quiet?: boolean;
}

/** ISO string from an RFC3339 string or epoch ms; undefined for null / 0 / junk */
export function iso(v: string | number | null | undefined): string | undefined {
	if (v === null || v === undefined || v === '' || v === 0) return undefined;
	const d = new Date(v);
	return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

export function mapRun(w: WireRoutineRun): RoutineRun {
	const state = w.state ?? (w.outcome ? 'done' : 'running');
	const outcome = state === 'running' || !w.outcome ? 'running' : w.outcome;
	const out: RoutineRun = {
		id: w.id,
		at: iso(w.started_at) ?? new Date(0).toISOString(),
		outcome,
		state
	};
	if (w.summary) out.summary = w.summary;
	if (w.kind) out.kind = w.kind;
	const fin = iso(w.finished_at);
	if (fin) out.finishedAt = fin;
	if (w.task_id) out.taskId = w.task_id;
	if (w.thread_id) out.threadId = w.thread_id;
	if (w.trigger_id) out.triggerId = w.trigger_id;
	return out;
}

export function mapTrigger(w: WireTrigger): RoutineTrigger {
	const out: RoutineTrigger = {
		id: w.id,
		routineId: w.routine_id,
		kind: 'webhook',
		name: w.name ?? '',
		tokenHint: w.token_hint ?? '',
		hasSecret: !!w.has_secret,
		enabled: w.enabled !== false,
		perHour: w.per_hour ?? 30
	};
	const last = iso(w.last_fired_at);
	if (last) out.lastFiredAt = last;
	return out;
}

export function mapRoutine(w: WireRoutine): Routine {
	const out: Routine = {
		id: w.id,
		botId: w.bot_id,
		name: w.name,
		instruction: w.instruction,
		schedules: (w.schedules ?? []).map((s) => (s.tz ? { cron: s.cron, tz: s.tz } : { cron: s.cron })),
		enabled: !!w.enabled,
		createdBy: w.created_by === 'bot' ? 'bot' : 'user'
	};
	const next = iso(w.next_run_at);
	if (next) out.nextRunAt = next;
	const last = iso(w.last_run_at);
	if (last) out.lastRunAt = last;
	if (w.runs) out.runs = w.runs.map(mapRun);
	if (w.triggers) out.triggers = w.triggers.map(mapTrigger);
	if (w.thread_id) out.threadId = w.thread_id;
	if (w.legacy_job_id) out.legacyJobId = w.legacy_job_id;
	if (typeof w.quiet === 'boolean') out.quiet = w.quiet;
	const c = iso(w.created_at);
	if (c) out.createdAt = c;
	const u = iso(w.updated_at);
	if (u) out.updatedAt = u;
	return out;
}

/** UI routine -> request body (trimmed; only sends `quiet` when the hub reported it) */
export function routineBody(r: Pick<Routine, 'name' | 'instruction' | 'schedules' | 'enabled' | 'quiet'>): RoutineBody {
	const b: RoutineBody = {
		name: r.name.trim(),
		instruction: r.instruction.trim(),
		schedules: r.schedules.map((s) => (s.tz ? { cron: s.cron.trim(), tz: s.tz } : { cron: s.cron.trim() })),
		enabled: r.enabled
	};
	if (typeof r.quiet === 'boolean') b.quiet = r.quiet;
	return b;
}

export function mapNewTrigger(w: { trigger: WireTrigger; token: string; url: string }): NewTrigger {
	return { trigger: mapTrigger(w.trigger), token: w.token, url: w.url };
}

export function mapUsage(w: WireUsage | null | undefined): BotUsage {
	const days = (w?.days ?? []).map((d) => ({
		day: d.day,
		requests: d.requests ?? 0,
		tokensIn: d.tokens_in ?? 0,
		tokensOut: d.tokens_out ?? 0
	}));
	const t = w?.total;
	const total = t
		? { requests: t.requests ?? 0, tokensIn: t.tokens_in ?? 0, tokensOut: t.tokens_out ?? 0 }
		: days.reduce(
				(a, d) => ({ requests: a.requests + d.requests, tokensIn: a.tokensIn + d.tokensIn, tokensOut: a.tokensOut + d.tokensOut }),
				{ requests: 0, tokensIn: 0, tokensOut: 0 }
			);
	return { days, total };
}

/** 1234 -> "1.2k", 340000 -> "340k", 2_500_000 -> "2.5M" */
export function compact(n: number): string {
	if (!Number.isFinite(n) || n < 0) return '0';
	if (n < 1000) return String(Math.round(n));
	const f = (v: number) => (v >= 100 ? String(Math.round(v)) : String(Math.round(v * 10) / 10));
	if (n < 1_000_000) return `${f(n / 1000)}k`;
	if (n < 1_000_000_000) return `${f(n / 1_000_000)}M`;
	return `${f(n / 1_000_000_000)}B`;
}

/** "1.2k requests · 340k tokens this week"; "" when there is no usage at all */
export function usageText(u: BotUsage | null | undefined, period = 'this week'): string {
	if (!u) return '';
	const tokens = u.total.tokensIn + u.total.tokensOut;
	if (u.total.requests <= 0 && tokens <= 0) return '';
	const r = u.total.requests;
	return `${compact(r)} ${r === 1 ? 'request' : 'requests'} · ${compact(tokens)} tokens ${period}`.trim();
}

/** Short webhook URL for display: host + a clipped path */
export function maskedTokenUrl(url: string, hint: string): string {
	const i = url.lastIndexOf('/');
	return `${i >= 0 ? url.slice(0, i + 1) : url}…${hint}`;
}

/**
 * The routine system-line meta a message may carry (see LineRoutine* in the hub contracts).
 * New rows carry `line` (the shared discriminator) and `type`; rows stored before only `type`.
 * `type` is always set on the result.
 */
export interface RoutineMeta {
	type: 'routine_created' | 'routine_ran';
	routine_id: string;
	routine_name?: string;
	bot_id?: string;
	created_by?: string;
	enabled?: boolean;
	run_id?: string;
	run_kind?: string;
	outcome?: string;
}
export function routineMeta(meta: unknown): RoutineMeta | null {
	let raw = meta;
	if (typeof raw === 'string') {
		try {
			raw = JSON.parse(raw);
		} catch {
			return null;
		}
	}
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
	const m = raw as Record<string, unknown>;
	const kind = m.line === 'routine_created' || m.line === 'routine_ran' ? m.line : m.type;
	if ((kind !== 'routine_created' && kind !== 'routine_ran') || typeof m.routine_id !== 'string' || !m.routine_id) return null;
	return { ...(m as unknown as RoutineMeta), type: kind };
}
