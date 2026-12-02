/**
 * Group-thread layout helpers: consecutive answers by the same bot form a run (one name label at the
 * top, the avatar on the last bubble), and "@everyone" / "@all" in a user message is a broadcast.
 */

export interface RunFlags {
	first: boolean;
	last: boolean;
}

/** For each entry: does it start / end a run? Non-answers (key null) break runs and get no flags. */
export function runFlags(items: { key: string | null }[]): (RunFlags | null)[] {
	return items.map((it, i) => {
		if (it.key === null) return null;
		const prev = items[i - 1]?.key ?? null;
		const next = items[i + 1]?.key ?? null;
		return { first: prev !== it.key, last: next !== it.key };
	});
}

const EVERYONE = /(^|[\s(])@(everyone|all)\b/i;
export function mentionsEveryone(text: string): boolean {
	return EVERYONE.test(text);
}

/** "Atlas is working…", "Atlas and Maya are working…", "Atlas, Maya and Kit are working…" */
export function workingLabel(names: string[]): string {
	const n = [...new Set(names)];
	if (!n.length) return '';
	if (n.length === 1) return `${n[0]} is working…`;
	return `${n.slice(0, -1).join(', ')} and ${n[n.length - 1]} are working…`;
}
