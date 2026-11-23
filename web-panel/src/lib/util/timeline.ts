import { ms } from './time';

/** One row of a chat's timeline. */
export type TimelineItem<M, T> =
	| { kind: 'msg'; m: M }
	| { kind: 'task'; t: T }
	/** two or more failed tasks in a row with nothing between them, shown folded */
	| { kind: 'failed'; tasks: T[] };

interface HasCreated {
	id: string;
	created_at: string | number;
}
interface HasStarted {
	id: string;
	started_at: string | number;
	status: string;
}

/**
 * Merges the thread's messages (oldest first) with the tasks that have no message of their own
 * (mission cycles that failed before replying, scheduled runs) by time, so a new message is never
 * drawn above older runs. Consecutive failed tasks fold into one 'failed' item.
 */
export function buildTimeline<M extends HasCreated, T extends HasStarted>(messages: M[], tasks: T[]): TimelineItem<M, T>[] {
	const ts = [...tasks].sort((a, b) => ms(a.started_at) - ms(b.started_at) || (a.id < b.id ? -1 : 1));
	const merged: TimelineItem<M, T>[] = [];
	let i = 0;
	for (const m of messages) {
		const at = ms(m.created_at);
		while (i < ts.length && ms(ts[i]!.started_at) < at) merged.push({ kind: 'task', t: ts[i++]! });
		merged.push({ kind: 'msg', m });
	}
	while (i < ts.length) merged.push({ kind: 'task', t: ts[i++]! });

	const out: TimelineItem<M, T>[] = [];
	let run: T[] = [];
	const flush = () => {
		if (run.length >= 2) out.push({ kind: 'failed', tasks: run });
		else for (const t of run) out.push({ kind: 'task', t });
		run = [];
	};
	for (const it of merged) {
		if (it.kind === 'task' && it.t.status === 'failed') {
			run.push(it.t);
			continue;
		}
		flush();
		out.push(it);
	}
	flush();
	return out;
}
