// A long chat reads like a log. The chat view folds it so the latest turns stay in front:
//   - everything above the last few things the user asked folds into one "Earlier in this chat" block
//     (with a short summary: what was asked, how many cycles ran, the latest result), opened on demand;
//   - a long run of mission cycles keeps only its last few; the rest fold into "N earlier cycles";
//   - failures the user already had time to see (older than ERROR_TTL_MS, and the user wrote again
//     since) are dropped from the chat. A failure the user never got past stays: otherwise a chat
//     whose last run failed overnight would end on the user's message with no reply and no error.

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

/**
 * A failed run the user had time to see: it ended more than ERROR_TTL_MS ago and the user wrote a
 * message after it ended (lastUserAt, ms). A failure with no known end time is never stale.
 */
export function staleFailure(
	t: { status?: string; finished_at?: Time } | undefined,
	lastUserAt: number,
	now = Date.now()
): boolean {
	if (!t || t.status !== 'failed') return false;
	const at = ms(t.finished_at ?? null);
	return !!at && now - at > ERROR_TTL_MS && lastUserAt > at;
}

export interface FoldRow {
	key: string;
	/** a message the user wrote (not a bot, not a cycle) */
	user: boolean;
	/** a mission cycle (its reply or its run) */
	cycle: boolean;
	/** the task this row belongs to (cycles are counted per task, not per row) */
	taskId?: string | null;
	/** never fold this row or anything after it (a run that is working or waits for the user) */
	pinned?: boolean;
}

export type FoldEntry<R> =
	| { kind: 'earlier'; key: string; rows: R[] }
	| { kind: 'cycles'; key: string; rows: R[] }
	| { kind: 'row'; key: string; row: R; index: number };

export interface FoldOpts {
	/** keep this row (and everything after it) out of the folded head: the reader is looking at it */
	keepFrom?: string | null;
}

/**
 * Folds rows (oldest first). openEarlier shows the folded head; openCycles lists the keys of cycle
 * runs the user opened (a run is keyed by its first row; a run stays open while any row it was
 * opened by is still in it).
 */
export function foldChat<R extends FoldRow>(
	rows: R[],
	openEarlier: boolean,
	openCycles: ReadonlySet<string>,
	opts: FoldOpts = {}
): FoldEntry<R>[] {
	let start = 0;
	if (!openEarlier && rows.length > FOLD_AFTER) {
		const users: number[] = [];
		rows.forEach((r, i) => r.user && users.push(i));
		const byTurns = users.length >= KEEP_TURNS ? users[users.length - KEEP_TURNS]! : 0;
		start = Math.max(0, Math.min(byTurns, rows.length - MIN_TAIL));
		const pinned = rows.findIndex((r) => r.pinned);
		if (pinned >= 0) start = Math.min(start, pinned);
		if (opts.keepFrom) {
			const k = rows.findIndex((r) => r.key === opts.keepFrom);
			if (k >= 0) start = Math.min(start, k);
		}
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
		const open = run.some((x) => openCycles.has(`cycles:${x.key}`));
		// keep the last KEEP_CYCLES distinct cycles (a cycle can be several rows: its run + replies);
		// a pinned row is never hidden
		let hide = 0;
		if (!open) {
			const seen = new Set<string>();
			let k = run.length;
			while (k > 0) {
				const id = run[k - 1]!.taskId ?? run[k - 1]!.key;
				if (!seen.has(id)) {
					if (seen.size >= KEEP_CYCLES) break;
					seen.add(id);
				}
				k--;
			}
			const firstPinned = run.findIndex((x) => x.pinned);
			hide = firstPinned >= 0 ? Math.min(k, firstPinned) : k;
		}
		if (hide > 0) out.push({ kind: 'cycles', key, rows: run.slice(0, hide) });
		for (let k = i + hide; k < j; k++) out.push({ kind: 'row', key: rows[k]!.key, row: rows[k]!, index: k });
		i = j;
	}
	return out;
}
