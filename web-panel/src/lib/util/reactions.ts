// Emoji reactions on a message: the quick set and the optimistic toggle.
import type { Reaction } from '$lib/api/types';

/** the six quick reactions, in picker order */
export const QUICK_REACTIONS = ['👍', '❤️', '😂', '🎉', '🤔', '👀'] as const;

/** the list after the user turns `emoji` on or off (counts follow, empty chips drop out) */
export function withReaction(list: Reaction[] | undefined, emoji: string, on: boolean): Reaction[] {
	const cur = list ?? [];
	const has = cur.find((r) => r.emoji === emoji);
	if (on) {
		if (has?.mine) return cur;
		if (has) return cur.map((r) => (r.emoji === emoji ? { ...r, count: r.count + 1, mine: true } : r));
		return [...cur, { emoji, count: 1, mine: true }];
	}
	if (!has?.mine) return cur;
	return cur.flatMap((r) => (r.emoji !== emoji ? [r] : r.count > 1 ? [{ ...r, count: r.count - 1, mine: false }] : []));
}

/** accessible name of a chip: "👍, 2 reactions" (the pressed state says whether it is mine) */
export function chipLabel(r: Reaction): string {
	return `${r.emoji}, ${r.count} ${r.count === 1 ? 'reaction' : 'reactions'}`;
}
