export function ms(v: string | number | null | undefined): number {
	if (v == null || v === '') return 0;
	if (typeof v === 'number') return v < 1e12 ? v * 1000 : v;
	const t = Date.parse(v);
	return Number.isNaN(t) ? 0 : t;
}

export function duration(msTotal: number): string {
	const s = Math.max(0, Math.round(msTotal / 1000));
	if (s < 60) return `${s}s`;
	const m = Math.floor(s / 60);
	if (m < 60) return `${m}m ${s % 60}s`;
	const h = Math.floor(m / 60);
	return `${h}h ${m % 60}m`;
}

export function ago(v: string | number | null | undefined, now = Date.now()): string {
	const t = ms(v);
	if (!t) return 'never';
	const d = Math.max(0, now - t);
	if (d < 45_000) return 'just now';
	const m = Math.round(d / 60_000);
	if (m < 60) return `${m}m ago`;
	const h = Math.round(m / 60);
	if (h < 24) return `${h}h ago`;
	const days = Math.round(h / 24);
	if (days < 30) return `${days}d ago`;
	return new Date(t).toLocaleDateString();
}

export function until(v: string | number | null | undefined, now = Date.now()): string {
	const t = ms(v);
	if (!t) return '–';
	const d = t - now;
	if (d <= 0) return 'now';
	const m = Math.round(d / 60_000);
	if (m < 60) return `in ${m}m`;
	const h = Math.round(m / 60);
	if (h < 48) return `in ${h}h`;
	return new Date(t).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
}

export function dayBucket(v: string | number, now = new Date()): 'Today' | 'Yesterday' | 'Earlier' {
	const t = ms(v);
	const start = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
	if (t >= start) return 'Today';
	if (t >= start - 86_400_000) return 'Yesterday';
	return 'Earlier';
}
