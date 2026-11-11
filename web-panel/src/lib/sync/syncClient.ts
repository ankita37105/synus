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
	maxBackoffMs?: number;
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

export class SyncClient {
	private ws: WebSocket | null = null;
	private closed = false;
	private attempt = 0;
	private timer: ReturnType<typeof setTimeout> | null = null;
	private lastSeq = 0;
	private readonly max: number;

	constructor(private readonly o: SyncClientOptions) {
		this.max = o.maxBackoffMs ?? 15_000;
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
			this.attempt = 0;
			this.o.onStatus('open');
			ws.send(JSON.stringify({ last_seq_id: this.lastSeq }));
		};
		ws.onmessage = (ev) => void this.onFrame(ev.data);
		ws.onerror = () => {
			/* onclose drives reconnect */
		};
		ws.onclose = () => {
			this.ws = null;
			if (this.closed) return;
			this.o.onStatus('reconnecting');
			this.o.onDisconnect?.();
			const backoff = Math.min(this.max, 500 * 2 ** this.attempt);
			this.attempt += 1;
			this.timer = setTimeout(() => void this.connect(), backoff + Math.random() * 0.3 * backoff);
		};
	}

	private async onFrame(data: unknown): Promise<void> {
		let parsed: unknown;
		try {
			parsed = typeof data === 'string' ? JSON.parse(data) : data;
		} catch {
			return;
		}
		const frames = Array.isArray(parsed) ? parsed : [parsed];
		const fresh: StoredEvent[] = [];
		for (const f of frames) {
			const ev = normalizeEvent(f);
			if (!ev) continue;
			if (ev.seqId > 0) {
				if (ev.seqId <= this.lastSeq) continue; // duplicate from replay overlap
				this.lastSeq = ev.seqId;
			}
			fresh.push(ev);
		}
		if (fresh.length === 0) return;
		this.o.onEvents(fresh);
		try {
			await this.o.db.persist(fresh.filter((e) => e.seqId > 0));
		} catch {
			/* storage full or unavailable: live state still works */
		}
	}
}
