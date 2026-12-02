// Ranking for the command palette: pure, so it is tested without a DOM.

export type PaletteGroup = 'action' | 'bot' | 'channel' | 'chat' | 'message';

export interface PaletteItem {
	id: string;
	group: PaletteGroup;
	label: string;
	/** second line / right-hand hint (a bot name, a shortcut, a preview) */
	hint?: string;
	/** extra words that also match */
	keywords?: string;
	/** tie-break within a score: lower first (recent chats, sidebar order) */
	order?: number;
}

export const GROUP_LABEL: Record<PaletteGroup, string> = { action: 'Actions', bot: 'Bots', channel: 'Channels', chat: 'Chats', message: 'Messages' };
const GROUP_ORDER: PaletteGroup[] = ['action', 'bot', 'channel', 'chat', 'message'];

const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/** 0 = no match; higher is better. One token against one text. */
export function scoreToken(token: string, text: string): number {
	const t = text.toLowerCase();
	if (!token) return 1;
	if (!t) return 0;
	if (t === token) return 100;
	if (t.startsWith(token)) return 80;
	if (new RegExp(`(^|[\\s\\-_./@])${escapeRe(token)}`).test(t)) return 60;
	if (t.includes(token)) return 40;
	// letters in order ("nb" matches "New bot")
	let i = 0;
	for (const ch of t) if (ch === token[i]) i++;
	return i === token.length && token.length >= 2 ? 15 : 0;
}

/** Every space separated token must match the label, keywords or hint; label matches count double. */
export function scoreItem(query: string, item: PaletteItem): number {
	const tokens = query.toLowerCase().split(/\s+/).filter(Boolean);
	if (!tokens.length) return 1;
	let total = 0;
	for (const tok of tokens) {
		const a = scoreToken(tok, item.label) * 2;
		const b = Math.max(scoreToken(tok, item.keywords ?? ''), scoreToken(tok, item.hint ?? '') * 0.5);
		const s = Math.max(a, b);
		if (s <= 0) return 0;
		total += s;
	}
	return total / tokens.length;
}

function byOrder(a: PaletteItem, b: PaletteItem): number {
	return (a.order ?? 0) - (b.order ?? 0);
}

/**
 * Items that match, best first. With an empty query: actions, bots, channels, then recent chats
 * (each group capped). Groups keep a fixed order when scores tie.
 */
export function rankItems(items: PaletteItem[], query: string, limit = 40): PaletteItem[] {
	const q = query.trim();
	if (!q) {
		const cap: Record<PaletteGroup, number> = { action: 8, bot: 9, channel: 5, chat: 6, message: 0 };
		const out: PaletteItem[] = [];
		for (const g of GROUP_ORDER) out.push(...items.filter((i) => i.group === g).sort(byOrder).slice(0, cap[g]));
		return out.slice(0, limit);
	}
	return items
		.map((item) => ({ item, s: scoreItem(q, item) }))
		.filter((x) => x.s > 0)
		.sort(
			(a, b) =>
				b.s - a.s ||
				GROUP_ORDER.indexOf(a.item.group) - GROUP_ORDER.indexOf(b.item.group) ||
				byOrder(a.item, b.item) ||
				a.item.label.length - b.item.label.length
		)
		.slice(0, limit)
		.map((x) => x.item);
}

/** Next index in a list of `n` rows, wrapping. `from` -1 = nothing active yet. */
export function stepIndex(from: number, n: number, dir: 1 | -1): number {
	if (n <= 0) return -1;
	if (from < 0) return dir === 1 ? 0 : n - 1;
	return (from + dir + n) % n;
}
