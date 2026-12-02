/** a gap longer than this between two timeline rows gets a centered time label */
export const STAMP_GAP_MS = 15 * 60_000;

const startOfDay = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

/**
 * "Today 1:55 PM", "Yesterday 11:13 PM", "Tuesday 11:13 PM" (within the last week), else
 * "Mar 3, 11:13 PM" (plus the year when it is not this year).
 */
export function stampLabel(at: number, now = Date.now()): string {
	if (!at) return '';
	const d = new Date(at);
	const time = d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
	const days = Math.round((startOfDay(new Date(now)) - startOfDay(d)) / 86_400_000);
	if (days <= 0) return `Today ${time}`;
	if (days === 1) return `Yesterday ${time}`;
	if (days < 7) return `${d.toLocaleDateString([], { weekday: 'long' })} ${time}`;
	const sameYear = d.getFullYear() === new Date(now).getFullYear();
	const date = d.toLocaleDateString([], sameYear ? { month: 'short', day: 'numeric' } : { month: 'short', day: 'numeric', year: 'numeric' });
	return `${date}, ${time}`;
}

/**
 * For rows in time order: the label to draw above each row (index -> label). The first row and any
 * row more than STAMP_GAP_MS after the previous timed row get one. Rows without a time get none.
 */
export function stampsFor(times: number[], now = Date.now()): Map<number, string> {
	const out = new Map<number, string>();
	let prev = 0;
	times.forEach((t, i) => {
		if (!t) return;
		if (!prev || t - prev > STAMP_GAP_MS) out.set(i, stampLabel(t, now));
		prev = t;
	});
	return out;
}
