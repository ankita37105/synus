// Routine schedules: friendly picker drafts <-> 5-field cron, plain-words text, validation.
// Pure helpers (no DOM, no Svelte) so they can be unit tested.
import type { Routine, RoutineRun, RoutineSchedule } from '$lib/bots/types';

/** Local extension until the shared Routine type gains it: "stay quiet unless something needs me". */
export type EditableRoutine = Routine & { quiet?: boolean };

/** A per-server cron job from today's Scheduled page, shown read-only in the routine list until moved. */
export interface LegacyJob {
	id: string;
	name: string;
	/** plain words or the raw cron */
	schedule: string;
	/** server it runs on */
	server?: string;
}

export type SchedulePreset = 'daily' | 'weekdays' | 'weekly' | 'monthly' | 'hours' | 'custom';

/** One picker row. A row with several times can turn into several crons (one per minute value). */
export interface ScheduleDraft {
	preset: SchedulePreset;
	/** "HH:MM", 24h */
	times: string[];
	/** 0 = Sunday … 6 = Saturday (weekly) */
	days: number[];
	/** 1..31 (monthly) */
	monthDay: number;
	/** every N hours */
	everyHours: number;
	/** raw cron (custom) */
	custom: string;
	tz: string;
}

export const PRESETS: { value: SchedulePreset; label: string }[] = [
	{ value: 'daily', label: 'Every day' },
	{ value: 'weekdays', label: 'Weekdays' },
	{ value: 'weekly', label: 'Weekly' },
	{ value: 'monthly', label: 'Monthly' },
	{ value: 'hours', label: 'Every few hours' },
	{ value: 'custom', label: 'Custom (cron)' }
];

export const HOUR_STEPS = [1, 2, 3, 4, 6, 8, 12];

export const DAY_NAMES = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
export const DAY_SHORT = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
/** Monday-first order for the day picker. */
export const WEEK_ORDER = [1, 2, 3, 4, 5, 6, 0];

/** The viewer's timezone, or UTC where Intl is missing. */
export function browserTz(): string {
	try {
		return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
	} catch {
		return 'UTC';
	}
}

/** Every IANA zone the browser knows, always including `keep` (the current value). */
export function timezones(keep?: string): string[] {
	let list: string[] = [];
	try {
		const fn = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf;
		list = fn ? fn('timeZone') : [];
	} catch {
		list = [];
	}
	const set = new Set(list.length ? list : ['UTC', browserTz()]);
	if (keep) set.add(keep);
	if (!set.has('UTC')) set.add('UTC');
	return [...set].sort();
}

export function newDraft(tz = browserTz()): ScheduleDraft {
	return { preset: 'daily', times: ['09:00'], days: [1], monthDay: 1, everyHours: 2, custom: '0 9 * * *', tz };
}

// ---------- text ----------

/** "9:00 AM", "12:30 PM". */
export function formatTime(h: number, m: number): string {
	const ap = h < 12 ? 'AM' : 'PM';
	const hh = h % 12 === 0 ? 12 : h % 12;
	return `${hh}:${String(m).padStart(2, '0')} ${ap}`;
}

/** "a", "a and b", "a, b and c". */
export function joinList(items: string[]): string {
	if (items.length <= 1) return items[0] ?? '';
	return `${items.slice(0, -1).join(', ')} and ${items[items.length - 1]}`;
}

export function ordinal(n: number): string {
	const t = n % 100;
	if (t >= 11 && t <= 13) return `${n}th`;
	return `${n}${['th', 'st', 'nd', 'rd'][n % 10] ?? 'th'}`;
}

/** "Every day", "Weekdays", "Weekends", "Every Friday", "Every Mon, Wed and Fri". */
export function daysText(days: number[]): string {
	const set = [...new Set(days.map((d) => (d === 7 ? 0 : d)))].sort((a, b) => a - b);
	if (set.length === 0 || set.length === 7) return 'Every day';
	if (set.join() === '1,2,3,4,5') return 'Weekdays';
	if (set.join() === '0,6') return 'Weekends';
	if (set.length === 1) return `Every ${DAY_NAMES[set[0]!]}`;
	const ordered = WEEK_ORDER.filter((d) => set.includes(d));
	return `Every ${joinList(ordered.map((d) => DAY_SHORT[d]!))}`;
}

// ---------- cron parsing ----------

const RANGES: [number, number][] = [
	[0, 59],
	[0, 23],
	[1, 31],
	[1, 12],
	[0, 7]
];
const FIELD_NAMES = ['minute', 'hour', 'day of month', 'month', 'weekday'];
const ITEM_RE = /^(\*|\d+(?:-\d+)?)(?:\/(\d+))?$/;

/** Plain-words problem with a 5-field cron, or null when it is fine. */
export function validateCron(expr: string): string | null {
	const parts = expr.trim().split(/\s+/).filter(Boolean);
	if (parts.length === 0) return 'Enter a cron expression, like “0 9 * * 1-5”.';
	if (parts.length !== 5) return 'Use 5 fields: minute, hour, day of month, month, weekday.';
	for (let i = 0; i < 5; i++) {
		const [lo, hi] = RANGES[i]!;
		for (const item of parts[i]!.split(',')) {
			const m = ITEM_RE.exec(item);
			if (!m) return `The ${FIELD_NAMES[i]} field “${parts[i]}” isn’t valid. Use numbers, *, ranges like 1-5, or steps like */2.`;
			if (m[2] !== undefined && Number(m[2]) < 1) return `The step in the ${FIELD_NAMES[i]} field must be 1 or more.`;
			if (m[1] !== '*') {
				const [a, b] = m[1]!.split('-').map(Number) as [number, number | undefined];
				for (const v of [a, b]) {
					if (v !== undefined && (v < lo || v > hi)) return `The ${FIELD_NAMES[i]} “${v}” is out of range (${lo}–${hi}).`;
				}
				if (b !== undefined && b < a) return `The ${FIELD_NAMES[i]} range “${m[1]}” runs backwards.`;
			}
		}
	}
	return null;
}

const NUM = /^\d+$/;
const numList = (f: string): number[] | null => {
	const out: number[] = [];
	for (const p of f.split(',')) {
		const r = /^(\d+)-(\d+)$/.exec(p);
		if (r) {
			for (let v = Number(r[1]); v <= Number(r[2]); v++) out.push(v);
		} else if (NUM.test(p)) out.push(Number(p));
		else return null;
	}
	return out;
};
const pad = (n: number) => String(n).padStart(2, '0');

/** Read a cron back into a picker row. Anything the presets can't express becomes "custom". */
export function cronToDraft(s: RoutineSchedule, fallbackTz = browserTz()): ScheduleDraft {
	const base: ScheduleDraft = { ...newDraft(s.tz || fallbackTz), preset: 'custom', custom: s.cron.trim() };
	if (validateCron(s.cron)) return base;
	const [mi, hr, dom, mon, dow] = s.cron.trim().split(/\s+/) as [string, string, string, string, string];
	if (mon !== '*') return base;
	// every N hours
	if (NUM.test(mi) && dom === '*' && dow === '*') {
		const step = hr === '*' ? 1 : /^\*\/(\d+)$/.exec(hr)?.[1];
		if (step !== undefined && Number(mi) === 0) {
			return { ...base, preset: 'hours', everyHours: Number(step), custom: s.cron.trim() };
		}
	}
	if (!NUM.test(mi)) return base;
	const hours = numList(hr);
	if (!hours || hours.length === 0) return base;
	const times = hours.sort((a, b) => a - b).map((h) => `${pad(h)}:${pad(Number(mi))}`);
	if (dom === '*' && dow === '*') return { ...base, preset: 'daily', times };
	if (dom === '*') {
		const days = numList(dow);
		if (!days) return base;
		const set = [...new Set(days.map((d) => (d === 7 ? 0 : d)))].sort((a, b) => a - b);
		if (set.length === 7) return { ...base, preset: 'daily', times };
		if (set.join() === '1,2,3,4,5') return { ...base, preset: 'weekdays', times };
		return { ...base, preset: 'weekly', times, days: set };
	}
	if (NUM.test(dom) && dow === '*') return { ...base, preset: 'monthly', times, monthDay: Number(dom) };
	return base;
}

/** Problem with a picker row, or null. */
export function draftError(d: ScheduleDraft): string | null {
	if (d.preset === 'custom') return validateCron(d.custom);
	if (d.preset === 'hours') return HOUR_STEPS.includes(d.everyHours) ? null : 'Pick how many hours apart.';
	if (d.times.length === 0) return 'Add a time of day.';
	if (d.times.some((t) => !/^([01]\d|2[0-3]):[0-5]\d$/.test(t))) return 'Enter each time as hours and minutes.';
	if (d.preset === 'weekly' && d.days.length === 0) return 'Pick at least one day.';
	if (d.preset === 'monthly' && !(Number.isInteger(d.monthDay) && d.monthDay >= 1 && d.monthDay <= 31))
		return 'Pick a day of the month from 1 to 31.';
	return null;
}

/** A picker row as one or more schedules: times sharing a minute share one cron ("15 9,13,17 * * *"). */
export function draftToSchedules(d: ScheduleDraft): RoutineSchedule[] {
	const tz = d.tz || undefined;
	if (d.preset === 'custom') return [{ cron: d.custom.trim().split(/\s+/).join(' '), tz }];
	if (d.preset === 'hours') return [{ cron: d.everyHours <= 1 ? '0 * * * *' : `0 */${d.everyHours} * * *`, tz }];
	const dom = d.preset === 'monthly' ? String(d.monthDay) : '*';
	const dow =
		d.preset === 'weekdays'
			? '1-5'
			: d.preset === 'weekly'
				? [...new Set(d.days)].sort((a, b) => a - b).join(',') || '*'
				: '*';
	const byMinute = new Map<number, number[]>();
	for (const t of d.times) {
		const [h, m] = t.split(':').map(Number) as [number, number];
		if (Number.isNaN(h) || Number.isNaN(m)) continue;
		const list = byMinute.get(m) ?? [];
		if (!list.includes(h)) list.push(h);
		byMinute.set(m, list);
	}
	return [...byMinute.entries()]
		.sort(([a], [b]) => a - b)
		.map(([m, hs]) => ({ cron: `${m} ${hs.sort((a, b) => a - b).join(',')} ${dom} * ${dow}`, tz }));
}

/** Schedules back into picker rows; rows that only differ by time of day are merged. */
export function schedulesToDrafts(list: RoutineSchedule[], fallbackTz = browserTz()): ScheduleDraft[] {
	const out: ScheduleDraft[] = [];
	for (const s of list) {
		const d = cronToDraft(s, fallbackTz);
		const twin =
			['daily', 'weekdays', 'weekly', 'monthly'].includes(d.preset) &&
			out.find(
				(o) =>
					o.preset === d.preset &&
					o.tz === d.tz &&
					o.monthDay === d.monthDay &&
					(d.preset !== 'weekly' || o.days.join() === d.days.join())
			);
		if (twin) twin.times = [...new Set([...twin.times, ...d.times])].sort();
		else out.push(d);
	}
	return out;
}

interface Described {
	/** what groups schedules together: "Every day", "Monthly on the 1st" */
	pattern: string;
	/** minutes after midnight, for sorting and joining */
	times: number[];
	/** text when there is no time list (every N hours, custom) */
	text?: string;
}

function describe(s: RoutineSchedule): Described {
	const d = cronToDraft(s, s.tz ?? 'UTC');
	if (d.preset === 'custom') {
		const mins = /^\*\/(\d{1,2}) \* \* \* \*$/.exec(s.cron.trim());
		if (mins) {
			const n = Number(mins[1]);
			return { pattern: `custom:${s.cron}`, times: [], text: n === 1 ? 'Every minute' : `Every ${n} minutes` };
		}
		return { pattern: `custom:${s.cron}`, times: [], text: `Custom: ${s.cron.trim()}` };
	}
	if (d.preset === 'hours')
		return { pattern: `hours:${d.everyHours}`, times: [], text: d.everyHours === 1 ? 'Every hour' : `Every ${d.everyHours} hours` };
	const pattern =
		d.preset === 'daily'
			? 'Every day'
			: d.preset === 'weekdays'
				? 'Weekdays'
				: d.preset === 'weekly'
					? daysText(d.days)
					: `Monthly on the ${ordinal(d.monthDay)}`;
	const times = d.times.map((t) => {
		const [h, m] = t.split(':').map(Number) as [number, number];
		return h * 60 + m;
	});
	return { pattern, times };
}

/**
 * Plain words for one or more schedules: "Weekdays at 9:00 AM",
 * "Every day at 9:15 AM, 1:15 PM and 5:15 PM". Different patterns are joined with "; ".
 * A timezone other than `viewerTz` is named once at the end of its group.
 */
export function schedulesText(list: RoutineSchedule[], viewerTz = browserTz()): string {
	if (!list.length) return 'No schedule yet';
	const groups: { key: string; d: Described; tz?: string }[] = [];
	for (const s of list) {
		const d = describe(s);
		const tz = s.tz && s.tz !== viewerTz ? s.tz : undefined;
		const key = `${d.pattern}|${tz ?? ''}`;
		const g = groups.find((x) => x.key === key);
		if (g) g.d.times = [...new Set([...g.d.times, ...d.times])];
		else groups.push({ key, d: { ...d, times: [...d.times] }, tz });
	}
	return groups
		.map(({ d, tz }) => {
			const base =
				d.text ??
				`${d.pattern} at ${joinList(
					d.times.sort((a, b) => a - b).map((t) => formatTime(Math.floor(t / 60), t % 60))
				)}`;
			return tz ? `${base} (${tz.replace(/_/g, ' ')})` : base;
		})
		.join('; ');
}

/** Plain words for one picker row (shown live under it). */
export function draftText(d: ScheduleDraft, viewerTz = browserTz()): string {
	if (draftError(d)) return '';
	return schedulesText(draftToSchedules(d), viewerTz);
}

// ---------- runs ----------

/** Newest run first. */
export function latestRun(runs: RoutineRun[] | undefined): RoutineRun | undefined {
	if (!runs?.length) return undefined;
	return [...runs].sort((a, b) => Date.parse(b.at) - Date.parse(a.at))[0];
}

/** A bot-made routine nobody has switched on yet (no scheduled runs, still off). */
export function awaitingEnable(r: Routine): boolean {
	return r.createdBy === 'bot' && !r.enabled && !(r.runs ?? []).some((x) => (x.kind ?? 'scheduled') === 'scheduled');
}

export const OUTCOME_LABEL: Record<RoutineRun['outcome'], string> = {
	quiet: 'Nothing to report',
	posted: 'Posted',
	failed: 'Failed',
	skipped: 'Skipped'
};

/** "Nov 24, 9:00 AM" (adds the year when it isn't this year). */
export function runTime(at: string, now = Date.now()): string {
	const d = new Date(at);
	if (Number.isNaN(d.getTime())) return at;
	const sameYear = d.getFullYear() === new Date(now).getFullYear();
	const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
	return `${months[d.getMonth()]} ${d.getDate()}${sameYear ? '' : `, ${d.getFullYear()}`}, ${formatTime(d.getHours(), d.getMinutes())}`;
}
