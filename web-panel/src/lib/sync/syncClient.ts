// syncClient.ts — WebSocket sync client + reactive stores.
//
// Lifecycle: open /ws → send {last_seq_id} → hub replays sync_events n+1..head
// then streams live deltas. Every event is persisted to IndexedDB (Dexie) and
// fanned out to Svelte stores. On drop we reconnect with capped backoff and
// replay from the durable watermark, so no event is lost across restarts.

import { readable, writable, type Readable } from 'svelte/store';
import { liveQuery } from 'dexie';
import { db, NexusDB } from './db';
import type {
  ConnectionStatus,
  MessagePayload,
  StatusPayload,
  StoredMessage,
  SubAgentDeltaPayload,
  SyncEvent,
  SyncEventKind,
  ToolCallPayload
} from './types';

// ---- wire normalisation -------------------------------------------------

function pick<T>(o: Record<string, unknown>, ...keys: string[]): T | undefined {
  for (const k of keys) if (o[k] != null) return o[k] as T;
  return undefined;
}

function toEpochMs(v: unknown): number {
  if (typeof v === 'number') return v < 1e12 ? v * 1000 : v; // tolerate seconds
  if (typeof v === 'string') {
    const t = Date.parse(v);
    if (!Number.isNaN(t)) return t;
  }
  return Date.now();
}

function decodePayload(raw: unknown): unknown {
  if (raw == null) return {};
  if (typeof raw === 'object') return raw; // hub sent embedded JSON
  if (typeof raw === 'string') {
    // Could be a JSON string, or Go's base64 encoding of []byte.
    try {
      return JSON.parse(raw);
    } catch {
      try {
        return JSON.parse(atob(raw));
      } catch {
        return { text: raw };
      }
    }
  }
  return {};
}

/** Normalise one hub frame (tolerant of field casing) into a SyncEvent. */
export function normalizeEvent(input: unknown): SyncEvent | null {
  if (!input || typeof input !== 'object') return null;
  const o = input as Record<string, unknown>;
  const seqId = Number(pick<number>(o, 'seqId', 'seq_id', 'SeqID') ?? 0);
  const kind = pick<SyncEventKind>(o, 'kind', 'Kind');
  if (!kind) return null;
  return {
    seqId,
    threadId: String(pick<string>(o, 'threadId', 'thread_id', 'ThreadID') ?? ''),
    kind,
    payload: decodePayload(pick(o, 'payload', 'Payload')),
    createdAt: toEpochMs(pick(o, 'createdAt', 'created_at', 'CreatedAt'))
  };
}

// ---- reactive stores ----------------------------------------------------

export interface ClientStores {
  /** Live WebSocket connection state. */
  status: Readable<ConnectionStatus>;
  /** Highest seq_id applied locally. */
  lastSeqId: Readable<number>;
  /** nodeId -> latest sub-agent delta state (accumulated output). */
  subAgents: Readable<Map<string, SubAgentState>>;
  /** threadId -> latest thread status. */
  threadStatus: Readable<Map<string, StatusPayload>>;
  /** Most recent tool calls, newest first (capped). */
  toolCalls: Readable<ToolCallPayload[]>;
}

export interface SubAgentState extends SubAgentDeltaPayload {
  /** full accumulated output across deltas */
  output: string;
  updatedAt: number;
}

export interface SyncClientOptions {
  /** WS endpoint. Defaults to /ws on the current origin. */
  url?: string;
  /** auth/session token sent as a `?token=` query param, if any. */
  token?: string;
  /** backoff ceiling in ms (default 15s). */
  maxBackoffMs?: number;
  /** override the Dexie instance (tests). */
  database?: NexusDB;
  /** inject a WebSocket constructor (tests/SSR). */
  socketFactory?: (url: string) => WebSocket;
}

// ---- client -------------------------------------------------------------

export class SyncClient {
  readonly stores: ClientStores;

  private readonly db: NexusDB;
  private readonly makeSocket: (url: string) => WebSocket;
  private readonly baseUrl: string;
  private readonly token?: string;
  private readonly maxBackoff: number;

  private ws: WebSocket | null = null;
  private manualClose = false;
  private attempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;

  private readonly _status = writable<ConnectionStatus>('idle');
  private readonly _lastSeqId = writable<number>(0);
  private readonly _subAgents = writable<Map<string, SubAgentState>>(new Map());
  private readonly _threadStatus = writable<Map<string, StatusPayload>>(new Map());
  private readonly _toolCalls = writable<ToolCallPayload[]>([]);

  constructor(opts: SyncClientOptions = {}) {
    this.db = opts.database ?? db;
    this.maxBackoff = opts.maxBackoffMs ?? 15_000;
    this.token = opts.token;
    this.baseUrl = opts.url ?? defaultWsUrl();
    this.makeSocket = opts.socketFactory ?? ((u) => new WebSocket(u));

    this.stores = {
      status: { subscribe: this._status.subscribe },
      lastSeqId: { subscribe: this._lastSeqId.subscribe },
      subAgents: { subscribe: this._subAgents.subscribe },
      threadStatus: { subscribe: this._threadStatus.subscribe },
      toolCalls: { subscribe: this._toolCalls.subscribe }
    };

    // Seed lastSeqId from the durable watermark.
    void this.db.getLastSeqId().then((n) => this._lastSeqId.set(n));
  }

  /** A Svelte store of the messages in a thread, live-updated from IndexedDB. */
  messages(threadId: string): Readable<StoredMessage[]> {
    const obs = liveQuery(() => this.db.messagesForThread(threadId));
    return readable<StoredMessage[]>([], (set) => {
      const sub = obs.subscribe({
        next: (rows) => set(rows),
        error: () => set([])
      });
      return () => sub.unsubscribe();
    });
  }

  async open(): Promise<void> {
    this.manualClose = false;
    await this.connect();
  }

  close(): void {
    this.manualClose = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this._status.set('closed');
    this.ws?.close(1000, 'client-close');
    this.ws = null;
  }

  /** Record a locally-sent message immediately (optimistic echo). */
  async echoLocalMessage(m: {
    id: string;
    threadId: string;
    role: MessagePayload['role'];
    content: string;
  }): Promise<void> {
    await this.db.putOptimistic({ ...m, createdAt: Date.now() });
  }

  async markMessageFailed(id: string): Promise<void> {
    await this.db.markFailed(id);
  }

  private async connect(): Promise<void> {
    const lastSeq = await this.db.getLastSeqId();
    const url = new URL(this.baseUrl);
    if (this.token) url.searchParams.set('token', this.token);

    this._status.set(this.attempt === 0 ? 'connecting' : 'reconnecting');
    const ws = this.makeSocket(url.toString());
    this.ws = ws;

    ws.onopen = () => {
      this.attempt = 0;
      this._status.set('open');
      ws.send(JSON.stringify({ last_seq_id: lastSeq }));
    };

    ws.onmessage = (ev) => {
      void this.onFrame(ev.data);
    };

    ws.onerror = () => {
      // onclose will follow and drive reconnect.
    };

    ws.onclose = () => {
      this.ws = null;
      if (this.manualClose) {
        this._status.set('closed');
        return;
      }
      this.scheduleReconnect();
    };
  }

  private scheduleReconnect(): void {
    this._status.set('reconnecting');
    const backoff = Math.min(this.maxBackoff, 500 * 2 ** this.attempt);
    const jitter = Math.random() * 0.3 * backoff;
    this.attempt += 1;
    this.reconnectTimer = setTimeout(() => void this.connect(), backoff + jitter);
  }

  private async onFrame(data: unknown): Promise<void> {
    let parsed: unknown;
    try {
      parsed = typeof data === 'string' ? JSON.parse(data) : data;
    } catch {
      return;
    }
    // The hub may batch replay as an array, or stream single events.
    const frames = Array.isArray(parsed) ? parsed : [parsed];
    for (const f of frames) {
      const ev = normalizeEvent(f);
      if (ev) await this.apply(ev);
    }
  }

  private async apply(ev: SyncEvent): Promise<void> {
    switch (ev.kind) {
      case 'message':
        await this.applyMessage(ev as SyncEvent<MessagePayload>);
        break;
      case 'subagent_delta':
        this.applySubAgent(ev as SyncEvent<SubAgentDeltaPayload>);
        await this.bumpSeq(ev.seqId);
        break;
      case 'status':
        this.applyStatus(ev as SyncEvent<StatusPayload>);
        await this.bumpSeq(ev.seqId);
        break;
      case 'tool_call':
        this.applyToolCall(ev as SyncEvent<ToolCallPayload>);
        await this.bumpSeq(ev.seqId);
        break;
    }
  }

  private async bumpSeq(seqId: number): Promise<void> {
    if (seqId <= 0) return;
    await this.db.setLastSeqId(seqId);
    this._lastSeqId.update((n) => (seqId > n ? seqId : n));
  }

  private async applyMessage(ev: SyncEvent<MessagePayload>): Promise<void> {
    const p = ev.payload;
    const row: StoredMessage = {
      id: p.id,
      threadId: p.threadId || ev.threadId,
      role: p.role,
      content: p.content ?? '',
      createdAt: p.createdAt ? toEpochMs(p.createdAt) : ev.createdAt,
      seqId: ev.seqId
    };
    await this.db.applyMessage(row);
    if (ev.seqId > 0) this._lastSeqId.update((n) => (ev.seqId > n ? ev.seqId : n));
  }

  private applySubAgent(ev: SyncEvent<SubAgentDeltaPayload>): void {
    const p = ev.payload;
    this._subAgents.update((m) => {
      const next = new Map(m);
      const prev = next.get(p.nodeId);
      next.set(p.nodeId, {
        ...p,
        threadId: p.threadId || ev.threadId,
        output: (prev?.output ?? '') + (p.delta ?? ''),
        updatedAt: ev.createdAt
      });
      return next;
    });
  }

  private applyStatus(ev: SyncEvent<StatusPayload>): void {
    const p = ev.payload;
    const threadId = p.threadId || ev.threadId;
    this._threadStatus.update((m) => {
      const next = new Map(m);
      next.set(threadId, { ...p, threadId });
      return next;
    });
  }

  private applyToolCall(ev: SyncEvent<ToolCallPayload>): void {
    const p = { ...ev.payload, threadId: ev.payload.threadId || ev.threadId };
    this._toolCalls.update((list) => {
      // Merge by id (start → ok/error) and keep newest-first, capped at 100.
      const rest = list.filter((t) => t.id !== p.id);
      return [p, ...rest].slice(0, 100);
    });
  }
}

function defaultWsUrl(): string {
  if (typeof window === 'undefined') return 'ws://localhost/ws';
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${proto}//${window.location.host}/ws`;
}

/** Convenience singleton for app-wide use. */
export function createSyncClient(opts?: SyncClientOptions): SyncClient {
  return new SyncClient(opts);
}
