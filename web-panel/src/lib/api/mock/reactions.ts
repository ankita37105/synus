// Mock hub: emoji reactions on messages (PUT/DELETE /api/messages/{id}/reactions/{emoji}). They live
// in memory per user (a reload starts clean); the thread's message list carries them.
import { S, emit, json, fail } from './state';
import { route } from './router';
import type { Reaction } from '../types';

const MAX = 12;
const sets = new Map<string, string[]>(); // `${uid}/${messageId}` -> emojis in the order they were set

/** one emoji: short, no letters, digits or spaces (same rule as the hub) */
export function validReaction(s: string): boolean {
	return !!s && s.length <= 64 && [...s].length <= 16 && !/[\p{L}\p{N}\s\p{Cc}]/u.test(s);
}

export function reactionsOf(uid: string, messageId: string): Reaction[] {
	return (sets.get(`${uid}/${messageId}`) ?? []).map((emoji) => ({ emoji, count: 1, mine: true }));
}

export function registerReactionRoutes() {
	const handler = (on: boolean) => ({ uid, m }: { uid: string; m: RegExpMatchArray }) => {
		const id = decodeURIComponent(m[1]);
		const emoji = decodeURIComponent(m[2]);
		const msg = S.messages.find((x) => x.id === id);
		if (!msg || !S.threads.some((t) => t.id === msg.thread_id && t.user_id === uid)) return fail(404, 'not_found', 'Message not found.');
		if (!validReaction(emoji)) return fail(400, 'invalid_reaction', 'Use a single emoji.');
		const key = `${uid}/${id}`;
		const cur = (sets.get(key) ?? []).filter((e) => e !== emoji);
		if (on) {
			if (cur.length >= MAX) return fail(400, 'invalid_reaction', 'That message has enough reactions.');
			cur.push(emoji);
		}
		if (cur.length) sets.set(key, cur);
		else sets.delete(key);
		const reactions = reactionsOf(uid, id);
		emit(uid, 'message_reaction', { thread_id: msg.thread_id, message_id: id, reactions }, msg.thread_id);
		return json(200, { message_id: id, thread_id: msg.thread_id, reactions });
	};
	route('PUT', '/api/messages/([^/]+)/reactions/([^/]+)', true, handler(true));
	route('DELETE', '/api/messages/([^/]+)/reactions/([^/]+)', true, handler(false));
}
