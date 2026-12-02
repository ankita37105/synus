// Pure helpers for the palette's message results: split a snippet into plain and highlighted parts.

export interface SnippetPart {
	text: string;
	hit: boolean;
}

/** Cut `snippet` at the hub's [start,end) UTF-16 offsets. Bad or overlapping offsets are ignored. */
export function highlightParts(snippet: string, matches: [number, number][] | undefined): SnippetPart[] {
	const out: SnippetPart[] = [];
	let at = 0;
	for (const [a, b] of matches ?? []) {
		if (!Number.isInteger(a) || !Number.isInteger(b) || a < at || b <= a || b > snippet.length) continue;
		if (a > at) out.push({ text: snippet.slice(at, a), hit: false });
		out.push({ text: snippet.slice(a, b), hit: true });
		at = b;
	}
	if (at < snippet.length) out.push({ text: snippet.slice(at), hit: false });
	return out.length ? out : [{ text: snippet, hit: false }];
}

/** Minimum query length (after trimming) before the hub is asked. */
export const MIN_MESSAGE_QUERY = 2;
export const MESSAGE_SEARCH_DEBOUNCE_MS = 200;
