// Old chat URLs -> bot URLs (Phase 1). Pure so they can be unit tested.
import type { Bot, Thread } from '$lib/api/types';

const enc = encodeURIComponent;

/** where /chat/<id> lives now: the bot's main chat for a DM, else /b/<bot>/t/<id> */
export function chatUrl(threadId: string, thread: Thread | undefined, botOf: (t: Thread) => Bot | null, fallbackBot: Bot | null): string {
	const bot = thread ? botOf(thread) : fallbackBot;
	const bid = bot?.id ?? 'default';
	if (thread && (thread.kind === 'dm' || (bot && bot.dm_thread_id === thread.id))) return `/b/${enc(bid)}`;
	return `/b/${enc(bid)}/t/${enc(threadId)}`;
}

/** keep the query (?settings=…, ?agents=1&agent=…) and hash across a redirect */
export function withQuery(path: string, url: URL, drop: string[] = []): string {
	const q = new URLSearchParams(url.search);
	for (const k of drop) q.delete(k);
	const s = q.toString();
	return `${path}${s ? `?${s}` : ''}${url.hash}`;
}
