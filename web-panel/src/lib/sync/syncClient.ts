// WebSocket sync client for GET /api/sync.
//
// open -> send {last_seq_id} -> hub replays everything after that seq_id, then
// streams live. Each frame is persisted to Dexie and handed to `onEvents`.
// Auth is the same-origin HttpOnly session cookie (no token in the URL).
// On drop we reconnect with capped, jittered backoff and resume from the durable
// watermark, so no event is lost across restarts or network blips.
import { MOCK } from '$lib/api/client';
import type { SyncEvent } from '$lib/api/types';
import { ms } from '$lib/util/time';
import type { SynusDB } from './db';
import type { ConnectionStatus, StoredEvent } from './types';

export interface SyncClientOptions {
	db: SynusDB;
	/** Called when the socket drops; lets the app probe whether the session was revoked. */
	onDisconnect?: () => void;
	/** Called with normalised events in seq order (already de-duplicated). */
	onEvents: (events: StoredEvent[]) => void;
	onStatus: (s: ConnectionStatus) => void;
	/**
	 * The hub's event log is behind ours (its database was reset or restored), so the local log and
	 * everything derived from it was dropped; the app should clear its in-memory state too.
	 */
	onReset?: () => void;
	/**
	 * The replay after connecting has delivered everything up to the hub's head (announced before
	 * the replay), so views may say "nothing here" instead of "loading". Called once per connection.
	 */
	onCaughtUp?: () => void;
	maxBackoffMs?: number;
	/** first reconnect delay; doubles per failed attempt (default 500 ms) */
	baseBackoffMs?: number;
	/** how long a connection must stay up before the reconnect backoff starts over (default 30 s) */
	stableMs?: number;
}

export function normalizeEvent(input: unknown): StoredEvent | null {
	if (!input || typeof input !== 'object') return null;
	const o = input as Partial<SyncEvent> & Record<string, unknown>;
	const kind = o.kind;
	if (!kind) return null;
	let payload: unknown = o.payload;
	if (typeof payload === 'string') {
		try {
			payload = JSON.parse(payload);
		} catch {
			/* leave as-is */
		}
	}
	return {
		seqId: Number(o.seq_id ?? (o as { seqId?: number }).seqId ?? 0),
		threadId: String(o.thread_id ?? ''),
		kind,
		payload: payload ?? {},
		createdAt: ms(o.created_at as string | number | undefined) || Date.now()
	};
}

function wsUrl(): string {
	const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
	return `${proto}//${location.host}/api/sync`;
}

/** at most this many frames are handled (and persisted) in one go */
const MAX_BATCH = 500;

export class SyncClient {
	private ws: WebSocket | null = null;
	private closed = false;
	private attempt = 0;
	private timer: ReturnType<typeof setTimeout> | null = null;
	private lastSeq = 0;
	private readonly max: number;
	private readonly base: number;
	private readonly stable: number;
	private stableTimer: ReturnType<typeof setTimeout> | null = null;
	private resetting = false;
	/** the hub's head for the current connection (null: not announced or already caught up) */
	private head: number | null = null;
	/** serialises frame handling so a reset cannot interleave with a persist */
	private chain: Promise<void> = Promise.resolve();
	/**
	 * Frames received but not handled yet. The hub sends one frame per event, so the replay after
	 * sign-in is thousands of frames: handling them one by one (an IndexedDB transaction and a UI
	 * update each) made a fresh browser take minutes. Frames that arrive while a batch is being
	 * handled are handled together in the next one.
	 */
	private queue: unknown[] = [];
	private draining = false;

	constructor(private readonly o: SyncClientOptions) {
		this.max = o.maxBackoffMs ?? 15_000;
		this.base = o.baseBackoffMs ?? 500;
		this.stable = o.stableMs ?? 30_000;
	}

	async open(): Promise<void> {
		this.closed = false;
		this.lastSeq = await this.o.db.getLastSeqId();
		await this.connect();
	}

	close(): void {
		this.closed = true;
		if (this.timer) clearTimeout(this.timer);
		this.timer = null;
		if (this.stableTimer) clearTimeout(this.stableTimer);
		this.stableTimer = null;
		this.o.onStatus('closed');
		this.ws?.close(1000, 'client-close');
		this.ws = null;
	}

	private async connect(): Promise<void> {
		if (this.closed) return;
		this.o.onStatus(this.attempt === 0 ? 'connecting' : 'reconnecting');
		let ws: WebSocket;
		if (MOCK) {
			const { MockSocket } = await import('$lib/api/mock');
			ws = new MockSocket() as unknown as WebSocket;
		} else {
			ws = new WebSocket(wsUrl());
		}
		this.ws = ws;
		ws.onopen = () => {
			// The backoff only starts over once this connection has proven stable: a hub that accepts
			// the socket and then closes it must not be retried every half second.
			if (this.stableTimer) clearTimeout(this.stableTimer);
			this.stableTimer = setTimeout(() => (this.attempt = 0), this.stable);
			this.o.onStatus('open');
			this.head = null;
			ws.send(JSON.stringify({ last_seq_id: this.lastSeq }));
		};
		ws.onmessage = (ev) => {
			this.queue.push(ev.data);
			if (this.draining) return;
			this.draining = true;
			this.chain = this.chain.then(() => this.drain()).catch(() => {});
		};
		ws.onerror = () => {
			/* onclose drives reconnect */
		};
		ws.onclose = () => {
			if (this.ws === ws) this.ws = null;
			if (this.stableTimer) clearTimeout(this.stableTimer);
			this.stableTimer = null;
			if (this.closed) return;
			this.o.onStatus('reconnecting');
			this.o.onDisconnect?.();
			if (this.resetting) {
				// local log was just cleared: ask for the full replay right away
				this.resetting = false;
				this.attempt = 0;
				this.timer = setTimeout(() => void this.connect(), 0);
				return;
			}
			const backoff = Math.min(this.max, this.base * 2 ** this.attempt);
			this.attempt += 1;
			this.timer = setTimeout(() => void this.connect(), backoff + Math.random() * 0.3 * backoff);
		};
	}

	/** handles queued frames in batches until the queue is empty */
	private async drain(): Promise<void> {
		try {
			while (this.queue.length > 0) {
				const batch = this.queue.splice(0, MAX_BATCH);
				await this.onFrames(batch);
			}
		} finally {
			this.draining = false;
		}
	}

	private async onFrames(datas: unknown[]): Promise<void> {
		if (this.resetting) return; // the log is being reset: everything resyncs on the next connection
		const frames: unknown[] = [];
		for (const data of datas) {
			try {
				const parsed = typeof data === 'string' ? JSON.parse(data) : data;
				if (Array.isArray(parsed)) frames.push(...parsed);
				else frames.push(parsed);
			} catch {
				/* not JSON: skip it */
			}
		}
		const fresh: StoredEvent[] = [];
		/** events of this batch by seq_id: not persisted yet, but already ours (replay overlap) */
		const inBatch = new Map<number, StoredEvent>();
		for (const f of frames) {
			// a hub that announces its head: behind our watermark means its log was reset
			const head = headOf(f);
			if (head !== null && head < this.lastSeq) return void (await this.resetLocal());
			if (head !== null) {
				this.head = head;
				if (head <= this.lastSeq) this.caughtUp();
			}
			const ev = normalizeEvent(f);
			if (!ev) continue;
			if (ev.seqId > 0) {
				if (ev.seqId <= this.lastSeq) {
					// A conforming hub only sends seq_ids above our watermark, so a low one is either a
					// harmless duplicate (we hold that very event) or proof the hub restarted its log.
					const stamped = !!f && typeof f === 'object' && (f as { created_at?: unknown }).created_at != null;
					if (await this.isForeign(ev, stamped, inBatch.get(ev.seqId))) return void (await this.resetLocal());
					continue; // duplicate from replay overlap
				}
				this.lastSeq = ev.seqId;
				inBatch.set(ev.seqId, ev);
			}
			fresh.push(ev);
		}
		if (fresh.length === 0) return;
		this.o.onEvents(fresh);
		if (this.head !== null && this.lastSeq >= this.head) this.caughtUp();
		try {
			await this.o.db.persist(fresh.filter((e) => e.seqId > 0));
		} catch {
			/* storage full or unavailable: live state still works */
		}
	}

	private caughtUp(): void {
		this.head = null;
		this.o.onCaughtUp?.();
	}

	/** True when we have a different event stored under this seq_id (or none at all): not a replay duplicate. */
	private async isForeign(ev: StoredEvent, stamped: boolean, pending?: StoredEvent): Promise<boolean> {
		try {
			const mine = pending ?? (await this.o.db.getEvent(ev.seqId));
			if (!mine) return true;
			return mine.kind !== ev.kind || mine.threadId !== ev.threadId || (stamped && mine.createdAt !== ev.createdAt);
		} catch {
			return false; // cannot tell: keep the old behaviour (ignore it)
		}
	}

	/**
	 * The hub's log is behind ours: forget the local log and resync from the start. Queued frames
	 * and the events of this batch are dropped with it (the full replay brings them again).
	 */
	private async resetLocal(): Promise<void> {
		this.queue = [];
		if (this.resetting) return;
		this.resetting = true;
		this.lastSeq = 0;
		try {
			await this.o.db.clearAll();
		} catch {
			/* storage unavailable: the in-memory watermark is reset anyway */
		}
		this.o.onReset?.();
		// reconnect so the hub replays everything from seq 0
		this.ws?.close();
	}
}

/** The hub's current head seq_id when a frame announces one (not an event). */
function headOf(frame: unknown): number | null {
	if (!frame || typeof frame !== 'object') return null;
	const o = frame as Record<string, unknown>;
	if ('kind' in o) return null;
	for (const k of ['head_seq_id', 'head_seq', 'max_seq_id']) {
		const v = o[k];
		if (typeof v === 'number' && Number.isFinite(v)) return v;
	}
	return null;
}
