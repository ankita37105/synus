// Pure helpers shared by the board, the work log and the brief (no DOM, no state).
import type { BoardBot, BoardStatus, WorkLogEntry } from '$lib/api/board';
import { colorFromId, isBotColor, isBotShape, lookFromAvatar } from '$lib/bots/look';
import type { BotLook } from '$lib/bots/types';

export const STATUS_LABEL: Record<BoardStatus, string> = {
	todo: 'To do',
	in_progress: 'In progress',
	blocked: 'Blocked',
	done: 'Done'
};

/** the avatar look of a bot; a stable look from the id when the bot is unknown */
export function botLook(bot: BoardBot | undefined, id: string): BotLook {
	const a = bot?.avatar as { shape?: string; color?: unknown } | undefined;
	if (a) {
		if (typeof a.color === 'number' && isBotColor(a.color)) return { shape: isBotShape(a.shape) ? a.shape : 'orb', color: a.color };
		return lookFromAvatar({ shape: a.shape as never, color: typeof a.color === 'string' ? a.color : '' });
	}
	return { shape: 'orb', color: colorFromId(id || 'x') };
}

/** a blocked move needs a reason (the hub answers reason_required) */
export function reasonError(status: BoardStatus, reason: string): string {
	return status === 'blocked' && !reason.trim() ? 'Say what is blocking it.' : '';
}

/** "Today", "Yesterday" or a date, for a unix-seconds time */
export function dayLabel(at: number, now = Date.now()): string {
	const d = new Date(at * 1000);
	const start = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
	const diff = Math.round((start(new Date(now)) - start(d)) / 86_400_000);
	if (diff <= 0) return 'Today';
	if (diff === 1) return 'Yesterday';
	return d.toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric' });
}

export interface DayGroup {
	day: string;
	entries: WorkLogEntry[];
}

/** newest-first entries -> one group per day, order kept */
export function groupByDay(entries: WorkLogEntry[], now = Date.now()): DayGroup[] {
	const out: DayGroup[] = [];
	for (const e of entries) {
		const day = dayLabel(e.at, now);
		const last = out[out.length - 1];
		if (last && last.day === day) last.entries.push(e);
		else out.push({ day, entries: [e] });
	}
	return out;
}

export const ORIGIN_LABEL: Record<string, string> = {
	user: 'You asked',
	routine: 'Routine',
	bot: 'Another bot',
	trigger: 'Trigger',
	delegate: 'Delegated'
};

export function timeOfDay(at: number): string {
	return new Date(at * 1000).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
}
