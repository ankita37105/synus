// @mentions in the composer, without the UI: rank bots for a query and find/replace the "@query"
// token at the caret. Ranking: name prefix > word start in the name > label prefix/word start >
// contains (name, then label). Case-insensitive; ties keep the caller's order.
import type { BotSummary } from '$lib/bots/types';

export interface ActiveMention {
	/** index of the "@" */
	start: number;
	/** text between "@" and the caret */
	query: string;
}

/** Longest "@query" we treat as a mention in progress. */
const MAX_QUERY = 40;

function norm(s: string | undefined): string {
	return (s ?? '').normalize('NFKD').replace(/[\u0300-\u036f]/g, '').toLowerCase();
}

function wordStart(hay: string, q: string): boolean {
	let i = hay.indexOf(q);
	while (i > 0) {
		if (/[\s\-_.()/]/.test(hay[i - 1])) return true;
		i = hay.indexOf(q, i + 1);
	}
	return false;
}

/** Lower is better; null = no match. */
export function mentionScore(bot: Pick<BotSummary, 'name' | 'label'>, query: string): number | null {
	const q = norm(query).trim();
	if (!q) return 0;
	const name = norm(bot.name);
	const label = norm(bot.label);
	const compact = name.replace(/\s+/g, '');
	if (name.startsWith(q) || compact.startsWith(q)) return 0;
	if (wordStart(name, q)) return 1;
	if (label && (label.startsWith(q) || wordStart(label, q))) return 2;
	if (name.includes(q) || compact.includes(q)) return 3;
	if (label.includes(q)) return 4;
	return null;
}

/** Bots matching the query, best first. An empty query lists every bot in the given order. */
export function rankBots<T extends Pick<BotSummary, 'name' | 'label'>>(bots: T[], query: string, limit = 8): T[] {
	const scored: { b: T; s: number; i: number }[] = [];
	bots.forEach((b, i) => {
		const s = mentionScore(b, query);
		if (s != null) scored.push({ b, s, i });
	});
	scored.sort((x, y) => x.s - y.s || x.i - y.i);
	return scored.slice(0, limit).map((x) => x.b);
}

/** What to type after "@" for this bot. Phase 0: the display name (see ComposerV2.md, open questions). */
export function mentionHandle(bot: Pick<BotSummary, 'name'>): string {
	return bot.name.trim().replace(/\s+/g, ' ');
}

/**
 * The "@query" being typed at the caret, or null. The "@" must start the text or follow
 * whitespace or an opening bracket (so "me@mail.com" is not a mention), and the query has no spaces.
 */
export function activeMention(text: string, caret: number): ActiveMention | null {
	const end = Math.max(0, Math.min(caret, text.length));
	for (let i = end - 1; i >= 0 && end - i <= MAX_QUERY + 1; i--) {
		const ch = text[i];
		if (/\s/.test(ch)) return null;
		if (ch === '@') {
			const before = i === 0 ? '' : text[i - 1];
			if (before && !/[\s([{"'“‘]/.test(before)) return null;
			return { start: i, query: text.slice(i + 1, end) };
		}
	}
	return null;
}

/**
 * Replace the mention token at [start, caret) (and the rest of that word after the caret) with
 * "@handle ", returning the new text and where the caret goes (after the space).
 */
export function insertMention(text: string, start: number, caret: number, handle: string): { text: string; caret: number } {
	let end = Math.max(start, Math.min(caret, text.length));
	while (end < text.length && !/\s/.test(text[end])) end++;
	const before = text.slice(0, start);
	const after = text.slice(end);
	const token = `@${handle}`;
	if (after.startsWith(' ')) return { text: before + token + after, caret: before.length + token.length + 1 };
	return { text: `${before}${token} ${after}`, caret: before.length + token.length + 1 };
}
