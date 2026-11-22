// Plain-words times for the Scheduled page: "next run today at 14:05", "last run 2h ago: finished ok".
import { ago, ms } from '$lib/util/time';

const DAY = 86_400_000;
const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

const hhmm = (d: Date) => `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
const startOfDay = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

/** "today at 14:05", "tomorrow at 09:00", "on Friday at 09:00", "on 3 Dec at 09:00", "in 12 minutes". */
export function whenText(v: string | number | null | undefined, now = Date.now()): string {
	const t = ms(v);
	if (!t) return '';
	const diff = t - now;
	if (diff <= 60_000) return 'in a moment';
	if (diff < 60 * 60_000) {
		const m = Math.round(diff / 60_000);
		return `in ${m} ${m === 1 ? 'minute' : 'minutes'}`;
	}
	const at = new Date(t);
	const days = Math.round((startOfDay(at) - startOfDay(new Date(now))) / DAY);
	if (days === 0) return `today at ${hhmm(at)}`;
	if (days === 1) return `tomorrow at ${hhmm(at)}`;
	if (days < 7) return `on ${WEEKDAYS[at.getDay()]} at ${hhmm(at)}`;
	const year = at.getFullYear() !== new Date(now).getFullYear() ? ` ${at.getFullYear()}` : '';
	return `on ${at.getDate()} ${MONTHS[at.getMonth()]}${year} at ${hhmm(at)}`;
}

/** The next-run line for a job: "Next run today at 14:05", or why it will not run. */
export function nextRunText(enabled: boolean, next: string | number | null | undefined, now = Date.now()): string {
	if (!enabled) return 'Paused. It will not run until you turn it back on.';
	const w = whenText(next, now);
	return w ? `Next run ${w}` : 'Waiting for its first run time';
}

/** One line about the last run. Keeps the agent's raw status word ("ok", "error") visible. */
export function lastRunText(
	status: string | null | undefined,
	at: string | number | null | undefined,
	error?: string | null,
	now = Date.now()
): string {
	if (!status) return 'Not run yet';
	const when = at ? ` ${ago(at, now)}` : '';
	if (status === 'ok') return `Last run${when}: finished ok`;
	if (status === 'running') return `Running now${when ? `, started${when}` : ''}`;
	if (status === 'error' || status === 'failed') return `Last run${when} failed${error ? `: ${error}` : ''}`;
	return `Last run${when}: ${status}${error ? `. ${error}` : ''}`;
}

/** Tone of the last result, for the status pill. */
export function lastRunTone(status: string | null | undefined): 'ok' | 'err' | 'neutral' {
	if (status === 'ok') return 'ok';
	if (status === 'error' || status === 'failed') return 'err';
	return 'neutral';
}
