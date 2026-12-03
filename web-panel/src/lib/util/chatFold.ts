// A long chat reads like a log. The chat view folds it so the latest turns stay in front:
//   - everything above the last few things the user asked folds into one "Earlier in this chat" block
//     (with a short summary: what was asked, how many cycles ran, the latest result), opened on demand;
//   - a long run of mission cycles keeps only its last few; the rest fold into "N earlier cycles";
//   - failures the user already had time to see (older than ERROR_TTL_MS) are dropped from the chat.

import { ms } from './time';

/** a failure stays in the chat this long, then it is cleared */
export const ERROR_TTL_MS = 60 * 60 * 1000;
/** folding starts when the chat has more rows than this */
export const FOLD_AFTER = 24;
/** rows always kept in front (at least) */
export const MIN_TAIL = 14;
/** the user's own messages kept in front (with everything after the oldest of them) */
export const KEEP_TURNS = 3;
/** mission cycles in a row kept visible; earlier ones fold */
export const KEEP_CYCLES = 3;

type Time = string | number | null | undefined;

/** a failed run that ended (or started) more than ERROR_TTL_MS ago */
export function staleFailure(t: { status?: string; finished_at?: Time; started_at?: Time } | undefined, now = Date.now()): boolean {
	if (!t || t.status !== 'failed') return false;
	const at = ms(t.finished_at ?? null) || ms(t.started_at ?? null);
	return !!at && now - at > ERROR_TTL_MS;
}

export interface FoldRow {
	key: string;
	/** a message the user wrote (not a bot, not a cycle) */
	user: boolean;
	/** a mission cycle (its reply or its run) */
	cycle: boolean;
}

export type FoldEntry<R> =
	| { kind: 'earlier'; key: string; rows: R[] }
	| { kind: 'cycles'; key: string; rows: R[] }
	| { kind: 'row'; key: string; row: R; index: number };

/**
 * Folds rows (oldest first). openEarlier shows the folded head; openCycles lists the keys of cycle
 * runs the user opened (a run is keyed by its first row).
 */
export function foldChat<R extends FoldRow>(rows: R[], openEarlier: boolean, openCycles: ReadonlySet<string>): FoldEntry<R>[] {
	let start = 0;
	if (!openEarlier && rows.length > FOLD_AFTER) {
		const users: number[] = [];
		rows.forEach((r, i) => r.user && users.push(i));
		const byTurns = users.length >= KEEP_TURNS ? users[users.length - KEEP_TURNS]! : 0;
		start = Math.max(0, Math.min(byTurns, rows.length - MIN_TAIL));
	}
	const out: FoldEntry<R>[] = [];
	if (start > 0) out.push({ kind: 'earlier', key: 'earlier', rows: rows.slice(0, start) });
	let i = start;
	while (i < rows.length) {
		const r = rows[i]!;
		if (!r.cycle) {
			out.push({ kind: 'row', key: r.key, row: r, index: i });
			i++;
			continue;
		}
		let j = i;
		while (j < rows.length && rows[j]!.cycle) j++;
		const run = rows.slice(i, j);
		const key = `cycles:${run[0]!.key}`;
		const hide = openCycles.has(key) ? 0 : Math.max(0, run.length - KEEP_CYCLES);
		if (hide > 0) out.push({ kind: 'cycles', key, rows: run.slice(0, hide) });
		for (let k = i + hide; k < j; k++) out.push({ kind: 'row', key: rows[k]!.key, row: rows[k]!, index: k });
		i = j;
	}
	return out;
}
