import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { SyncClient, normalizeEvent } from '$lib/sync/syncClient';
import { SynusDB } from '$lib/sync/db';
import type { StoredEvent } from '$lib/sync/types';

class FakeWS {
	static instances: FakeWS[] = [];
	onopen: (() => void) | null = null;
	onmessage: ((e: { data: unknown }) => void) | null = null;
	onclose: (() => void) | null = null;
	onerror: (() => void) | null = null;
	sent: string[] = [];
	closed = false;
	constructor(public url: string) {
		FakeWS.instances.push(this);
	}
	send(d: string) {
		this.sent.push(d);
	}
	close() {
		this.closed = true;
	}
	open() {
		this.onopen?.();
	}
	push(frames: unknown) {
		this.onmessage?.({ data: typeof frames === 'string' ? frames : JSON.stringify(frames) });
	}
	drop() {
		this.onclose?.();
	}
}

const ev = (seq: number, kind = 'message', extra: Record<string, unknown> = {}) => ({
	seq_id: seq,
	thread_id: 't1',
	kind,
	payload: { id: `m${seq}` },
	created_at: 1000 + seq,
	...extra
});

let n = 0;
// frames are handled one at a time, each waiting for its IndexedDB write
const flush = () => new Promise((r) => setTimeout(r, 25));

async function setup() {
	const db = new SynusDB(`test-${++n}-${Math.random()}`);
	const got: StoredEvent[][] = [];
	const statuses: string[] = [];
	const client = new SyncClient({
		db,
		onEvents: (e) => got.push(e),
		onStatus: (s) => statuses.push(s),
		maxBackoffMs: 50
	});
	await client.open();
	const ws = FakeWS.instances.at(-1)!;
	return { db, got, statuses, client, ws };
}

beforeEach(() => {
	FakeWS.instances = [];
	vi.stubGlobal('WebSocket', FakeWS);
});
afterEach(() => vi.unstubAllGlobals());

describe('normalizeEvent', () => {
	it('maps wire fields and parses string payloads', () => {
		const e = normalizeEvent({ seq_id: 5, thread_id: 't', kind: 'step', payload: '{"a":1}', created_at: '2026-01-01T00:00:00Z' })!;
		expect(e.seqId).toBe(5);
		expect(e.threadId).toBe('t');
		expect(e.payload).toEqual({ a: 1 });
		expect(e.createdAt).toBe(Date.parse('2026-01-01T00:00:00Z'));
	});
	it('rejects junk and kind-less frames', () => {
		expect(normalizeEvent(null)).toBeNull();
		expect(normalizeEvent('x')).toBeNull();
		expect(normalizeEvent({ seq_id: 1 })).toBeNull();
	});
	it('keeps an unparseable string payload as-is', () => {
		expect(normalizeEvent({ seq_id: 1, kind: 'delta', payload: 'not json' })!.payload).toBe('not json');
	});
});

describe('SyncClient replay and dedupe', () => {
	it('sends last_seq_id on open and connects without any token (cookie auth)', async () => {
		const { ws, statuses } = await setup();
		expect(ws.url).toContain('/api/sync');
		expect(ws.url).not.toMatch(/token|auth/i);
		expect(new URL(ws.url).search).toBe('');
		ws.open();
		expect(JSON.parse(ws.sent[0]!)).toEqual({ last_seq_id: 0 });
		expect(statuses).toEqual(['connecting', 'open']);
	});

	it('resumes from the durable watermark after a restart', async () => {
		const first = await setup();
		first.ws.open();
		first.ws.push([ev(1), ev(2), ev(3)]);
		await flush();
		await flush();
		first.client.close();
		const client2 = new SyncClient({ db: first.db, onEvents: () => {}, onStatus: () => {} });
		await client2.open();
		const ws2 = FakeWS.instances.at(-1)!;
		ws2.open();
		expect(JSON.parse(ws2.sent[0]!)).toEqual({ last_seq_id: 3 });
		client2.close();
	});

	it('drops duplicate and out-of-order-old seq_ids, delivering only fresh events', async () => {
		const { ws, got, db } = await setup();
		ws.open();
		ws.push([ev(1), ev(2)]);
		ws.push([ev(2), ev(3)]); // replay overlap
		ws.push(ev(1)); // stale single frame
		ws.push([ev(2), ev(3)]);
		await flush();
		await flush();
		const seqs = got.flat().map((e) => e.seqId);
		expect(seqs).toEqual([1, 2, 3]);
		expect(await db.getLastSeqId()).toBe(3);
		expect((await db.loadAll()).map((e) => e.seqId)).toEqual([1, 2, 3]);
	});

	it('handles a burst of single-event frames (the replay) in a few batches, in order', async () => {
		const { ws, got, db } = await setup();
		ws.open();
		for (let i = 1; i <= 1200; i++) ws.push(ev(i));
		for (let k = 0; k < 10; k++) await flush();
		const seqs = got.flat().map((e) => e.seqId);
		expect(seqs).toEqual(Array.from({ length: 1200 }, (_, i) => i + 1));
		expect(got.length).toBeLessThanOrEqual(5); // not one hand-off per frame
		expect(await db.getLastSeqId()).toBe(1200);
	});

	it('does not emit anything for a frame that is entirely duplicates', async () => {
		const { ws, got } = await setup();
		ws.open();
		ws.push([ev(1)]);
		ws.push([ev(1)]);
		await flush();
		expect(got).toHaveLength(1);
	});

	it('ignores malformed JSON frames', async () => {
		const { ws, got } = await setup();
		ws.open();
		ws.push('{not json');
		ws.push([ev(1)]);
		await flush();
		expect(got.flat().map((e) => e.seqId)).toEqual([1]);
	});

	it('passes through seq-less events but does not persist them', async () => {
		const { ws, got, db } = await setup();
		ws.open();
		ws.push([ev(0)]);
		ws.push([ev(0)]);
		await flush();
		await flush();
		expect(got.flat()).toHaveLength(2);
		expect(await db.loadAll()).toHaveLength(0);
	});

	it('reconnects with backoff and resumes from the last seq', async () => {
		const { ws, statuses, client } = await setup();
		ws.open();
		ws.push([ev(1), ev(2)]);
		await flush();
		ws.drop();
		expect(statuses.at(-1)).toBe('reconnecting');
		await new Promise((r) => setTimeout(r, 120));
		expect(FakeWS.instances).toHaveLength(2);
		const ws2 = FakeWS.instances[1]!;
		ws2.open();
		// the in-memory watermark is kept across reconnects (not just the DB one)
		expect(JSON.parse(ws2.sent[0]!)).toEqual({ last_seq_id: 2 });
		ws2.push([ev(2), ev(3)]);
		client.close();
	});

	it('close() stops reconnecting', async () => {
		const { ws, client, statuses } = await setup();
		ws.open();
		client.close();
		ws.drop();
		await new Promise((r) => setTimeout(r, 80));
		expect(FakeWS.instances).toHaveLength(1);
		expect(statuses.at(-1)).toBe('closed');
	});
});

describe('SyncClient: hub log behind the local watermark (DB reset or restore)', () => {
	async function setupReset() {
		const db = new SynusDB(`test-reset-${++n}-${Math.random()}`);
		const got: StoredEvent[][] = [];
		let resets = 0;
		const client = new SyncClient({
			db,
			onEvents: (e) => got.push(e),
			onStatus: () => {},
			onReset: () => resets++,
			maxBackoffMs: 50,
			baseBackoffMs: 10
		});
		await client.open();
		const ws = FakeWS.instances.at(-1)!;
		ws.open();
		ws.push([ev(1), ev(2), ev(3), ev(4), ev(5)]);
		await flush();
		await flush();
		return { db, got, client, ws, resets: () => resets };
	}

	it('an event we never had below the watermark resets the local log and resyncs from 0', async () => {
		const { db, got, client, ws, resets } = await setupReset();
		expect(await db.getLastSeqId()).toBe(5);
		// the hub restarted its log: seq 1 again, but a different event than the one we stored
		ws.push(ev(1, 'task_update', { created_at: 999_999 }));
		await flush();
		await flush();
		expect(resets()).toBe(1);
		expect(await db.getLastSeqId()).toBe(0);
		expect(await db.loadAll()).toHaveLength(0);
		expect(ws.closed).toBe(true);

		ws.drop();
		await new Promise((r) => setTimeout(r, 40));
		const ws2 = FakeWS.instances.at(-1)!;
		expect(ws2).not.toBe(ws);
		ws2.open();
		expect(JSON.parse(ws2.sent[0]!)).toEqual({ last_seq_id: 0 }); // full replay
		ws2.push([ev(1, 'message', { created_at: 999_999 }), ev(2, 'message', { created_at: 999_999 })]);
		await flush();
		await flush();
		expect(got.at(-1)!.map((e) => e.seqId)).toEqual([1, 2]);
		expect(await db.getLastSeqId()).toBe(2);
		client.close();
	});

	it('a head announcement behind the watermark resets too', async () => {
		const { db, client, ws, resets } = await setupReset();
		ws.push({ head_seq_id: 2 });
		await flush();
		await flush();
		expect(resets()).toBe(1);
		expect(await db.getLastSeqId()).toBe(0);
		client.close();
	});

	it('a head at or above the watermark, and identical replay duplicates, do not reset', async () => {
		const { db, client, ws, resets } = await setupReset();
		ws.push({ head_seq_id: 5 });
		ws.push([ev(4), ev(5)]); // the very events we already hold
		await flush();
		await flush();
		expect(resets()).toBe(0);
		expect(await db.getLastSeqId()).toBe(5);
		expect(ws.closed).toBe(false);
		client.close();
	});

	it('frames that arrive while resetting cannot move the watermark', async () => {
		const { db, client, ws } = await setupReset();
		ws.push(ev(2, 'task_update', { created_at: 777 }));
		ws.push([ev(7, 'message', { created_at: 777 })]); // late frame from the closing socket
		await flush();
		await flush();
		await flush();
		expect(await db.getLastSeqId()).toBe(0);
		client.close();
	});
});

describe('SyncClient: caught up', () => {
	it('reports caught up once the replay reaches the announced head (once per connection)', async () => {
		const db = new SynusDB(`test-caught-${++n}-${Math.random()}`);
		let caught = 0;
		const client = new SyncClient({ db, onEvents: () => {}, onStatus: () => {}, onCaughtUp: () => caught++ });
		await client.open();
		const ws = FakeWS.instances.at(-1)!;
		ws.open();
		ws.push({ head_seq_id: 3 });
		ws.push([ev(1), ev(2)]);
		await flush();
		await flush();
		expect(caught).toBe(0); // still replaying
		ws.push([ev(3)]);
		await flush();
		await flush();
		expect(caught).toBe(1);
		ws.push([ev(4)]); // live events afterwards do not report again
		await flush();
		expect(caught).toBe(1);
		client.close();
	});

	it('an empty log (head 0) is caught up right away', async () => {
		const db = new SynusDB(`test-caught0-${++n}-${Math.random()}`);
		let caught = 0;
		const client = new SyncClient({ db, onEvents: () => {}, onStatus: () => {}, onCaughtUp: () => caught++ });
		await client.open();
		const ws = FakeWS.instances.at(-1)!;
		ws.open();
		ws.push({ head_seq_id: 0 });
		await flush();
		await flush();
		expect(caught).toBe(1);
		client.close();
	});
});

describe('SyncClient: reconnect backoff', () => {
	const delay = (ms: number) => new Promise((r) => setTimeout(r, ms));
	async function setupBackoff(stableMs: number) {
		const db = new SynusDB(`test-backoff-${++n}-${Math.random()}`);
		const client = new SyncClient({
			db,
			onEvents: () => {},
			onStatus: () => {},
			maxBackoffMs: 10_000,
			baseBackoffMs: 40,
			stableMs
		});
		await client.open();
		return client;
	}

	it('keeps growing when the hub accepts the socket and then closes it right away', async () => {
		const client = await setupBackoff(5_000);
		const first = FakeWS.instances.at(-1)!;
		first.open();
		first.drop(); // attempt 0: about 40-52 ms
		await delay(25);
		expect(FakeWS.instances).toHaveLength(1);
		await delay(50);
		expect(FakeWS.instances).toHaveLength(2);

		const second = FakeWS.instances.at(-1)!;
		second.open(); // opened, but not for long: the backoff must NOT start over
		second.drop(); // attempt 1: about 80-104 ms, not about 40
		await delay(60);
		expect(FakeWS.instances).toHaveLength(2);
		await delay(70);
		expect(FakeWS.instances).toHaveLength(3);
		client.close();
	});

	it('starts over once a connection stayed up long enough', async () => {
		const client = await setupBackoff(30);
		const first = FakeWS.instances.at(-1)!;
		first.open();
		first.drop();
		await delay(90);
		expect(FakeWS.instances).toHaveLength(2);

		const second = FakeWS.instances.at(-1)!;
		second.open();
		await delay(60); // longer than stableMs
		second.drop(); // backoff is back to the first step: about 40-52 ms
		await delay(90);
		expect(FakeWS.instances).toHaveLength(3);
		client.close();
	});
});
