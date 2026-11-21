// Unread counts per chat: finished tasks after the last seq the user has seen there
// (GET /api/unread, PUT /api/threads/{id}/seen; docs/autonomy-contract.md 4.2 and 5).
// live.svelte.ts feeds it: note() for every event's seq, finished() when a live task ends.
import { api } from '$lib/api';
import type { StoredEvent } from '$lib/sync/types';

class UnreadState {
	/** thread_id -> number of finished tasks the user has not looked at */
	counts = $state<Record<string, number>>({});
	/** the chat open on screen right now: its tasks never count as unread */
	active = $state<string | null>(null);
	/** thread_id -> newest sync seq seen in the stream (what markRead sends) */
	private lastSeq: Record<string, number> = {};
	/** thread_id -> seq already sent as seen (so we don't repeat the PUT) */
	private sent: Record<string, number> = {};
	private timers: Record<string, ReturnType<typeof setTimeout>> = {};

	total = $derived(Object.values(this.counts).reduce((n, c) => n + (c > 0 ? c : 0), 0));

	count(threadId: string): number {
		return this.counts[threadId] ?? 0;
	}
	/** the newest sync seq of a chat (pass it to api.digest before marking the chat read) */
	seqOf(threadId: string): number {
		return this.lastSeq[threadId] ?? 0;
	}
	/** the seq last sent as seen for a chat (the "since" of a digest of what happened after) */
	seenSeq(threadId: string): number {
		return this.sent[threadId] ?? 0;
	}

	async load(): Promise<void> {
		try {
			const threads = await api.unread();
			const next: Record<string, number> = {};
			for (const [id, n] of Object.entries(threads ?? {})) if (typeof n === 'number' && n > 0 && id !== this.active) next[id] = n;
			this.counts = next;
		} catch {
			/* older hub without /api/unread: no badges */
		}
	}

	/** every stored or live event: remember the newest seq per chat */
	note(ev: StoredEvent): void {
		if (!ev.threadId || !ev.seqId) return;
		if (ev.seqId > (this.lastSeq[ev.threadId] ?? 0)) this.lastSeq[ev.threadId] = ev.seqId;
	}

	/** a live task of this chat finished (not a replay): one more unread unless the chat is open */
	finished(threadId: string): void {
		if (!threadId) return;
		if (threadId === this.active) {
			this.markReadSoon(threadId);
			return;
		}
		this.counts = { ...this.counts, [threadId]: (this.counts[threadId] ?? 0) + 1 };
	}

	/** the user opened a chat (null = none): it is read from now on */
	open(threadId: string | null): void {
		this.active = threadId;
		if (threadId) void this.markRead(threadId);
	}

	/** clear the badge and tell the hub (seen seq only moves forward) */
	async markRead(threadId: string): Promise<void> {
		if (!threadId) return;
		if (this.counts[threadId]) {
			const next = { ...this.counts };
			delete next[threadId];
			this.counts = next;
		}
		const seq = this.lastSeq[threadId] ?? 0;
		if (seq <= (this.sent[threadId] ?? 0)) return;
		this.sent[threadId] = seq;
		try {
			await api.markSeen(threadId, seq);
		} catch {
			delete this.sent[threadId]; // try again next time
		}
	}

	private markReadSoon(threadId: string) {
		clearTimeout(this.timers[threadId]);
		this.timers[threadId] = setTimeout(() => void this.markRead(threadId), 500);
	}

	reset(): void {
		for (const t of Object.values(this.timers)) clearTimeout(t);
		this.timers = {};
		this.counts = {};
		this.active = null;
		this.lastSeq = {};
		this.sent = {};
	}
}

export const unread = new UnreadState();
