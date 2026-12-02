// Mock hub: GET /api/search/messages?q=&limit= — the palette's message search over the signed-in
// user's own threads (case-insensitive, every word must match, newest first).
import { S, json } from './state';
import { route } from './router';

const SNIP = 140;

export function registerSearchRoutes() {
	route('GET', '/api/search/messages', true, ({ uid, q }) => {
		const terms = [...new Set((q.get('q') ?? '').toLowerCase().split(/\s+/).filter(Boolean))].slice(0, 5);
		const n = Number(q.get('limit') ?? 20);
		const limit = Math.min(Math.max(Number.isFinite(n) && n > 0 ? n : 20, 1), 50);
		if (!terms.length) return json(200, { results: [] });
		const results = [];
		for (const msg of [...S.messages].sort((a, b) => Number(b.created_at) - Number(a.created_at))) {
			if (msg.role === 'system') continue;
			const lc = msg.content.replace(/\s+/g, ' ').toLowerCase();
			if (!terms.every((t) => lc.includes(t))) continue;
			const th = S.threads.find((t) => t.id === msg.thread_id && t.user_id === uid);
			if (!th) continue;
			const flat = msg.content.replace(/\s+/g, ' ');
			const first = Math.min(...terms.map((t) => lc.indexOf(t)));
			const start = Math.max(0, first - SNIP / 4);
			const end = Math.min(flat.length, start + SNIP);
			const pre = start > 0 ? '…' : '';
			const snippet = pre + flat.slice(start, end) + (end < flat.length ? '…' : '');
			const matches: [number, number][] = [];
			const win = flat.slice(start, end).toLowerCase();
			for (const t of terms) {
				for (let i = win.indexOf(t); i >= 0; i = win.indexOf(t, i + t.length)) matches.push([pre.length + i, pre.length + i + t.length]);
			}
			matches.sort((a, b) => a[0] - b[0]);
			const merged: [number, number][] = [];
			for (const m of matches) {
				const last = merged[merged.length - 1];
				if (last && m[0] <= last[1]) last[1] = Math.max(last[1], m[1]);
				else merged.push([...m]);
			}
			results.push({
				message_id: msg.id, thread_id: th.id, thread_title: th.title, thread_kind: th.kind ?? '',
				bot_id: th.bot_id ?? '', role: msg.role, snippet, matches: merged, created_at: msg.created_at
			});
			if (results.length >= limit) break;
		}
		return json(200, { results });
	});
}
