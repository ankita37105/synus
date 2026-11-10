import type {
  AgentRunRequest,
  AgentRunResponse,
  AuthResponse,
  Balance,
  ChatCompletion,
  ChatCompletionChunk,
  ChatCompletionRequest,
  CheckoutRequest,
  CheckoutResponse,
  Credentials,
  DeleteKeyResponse,
  ErrorEnvelope,
  EventsResponse,
  Health,
  KeyList,
  RegisterVpsRequest,
  SaveKeyRequest,
  SavedKey,
  SyncEvent,
  Thread,
  ThreadList,
  VirtualKey,
  Vps,
  VpsResponse,
  WorkerEventRequest,
  WorkerHeartbeatRequest,
  WorkerLoginRequest,
  WorkerSession,
  WorkerTask,
} from "./types.js";

/** Non-2xx response. `message` comes from the `{error:{message}}` envelope. */
export class NexusError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.name = "NexusError";
    this.status = status;
  }
  /** 401: token missing/invalid/expired; log in again. */
  get isUnauthorized(): boolean {
    return this.status === 401;
  }
  /** 402: insufficient credit balance (gateway). */
  get isPaymentRequired(): boolean {
    return this.status === 402;
  }
}

export interface NexusClientOptions {
  /** Origin of the hub, e.g. `https://hub.example.com`. */
  baseUrl: string;
  /** Session token. Can also be set later via `setToken` / `login`. */
  token?: string;
  /** Custom fetch implementation (defaults to global `fetch`). */
  fetch?: typeof fetch;
}

type ChatReq = Omit<ChatCompletionRequest, "stream">;

export class NexusClient {
  readonly baseUrl: string;
  private token: string | undefined;
  private readonly fetchImpl: typeof fetch;

  constructor(opts: NexusClientOptions) {
    this.baseUrl = opts.baseUrl.replace(/\/+$/, "");
    this.token = opts.token;
    const f = opts.fetch ?? globalThis.fetch;
    if (!f) throw new Error("No fetch implementation available; pass options.fetch");
    this.fetchImpl = (input, init) => f(input, init);
  }

  getToken(): string | undefined {
    return this.token;
  }

  setToken(token: string | undefined): void {
    this.token = token;
  }

  /** ws(s):// URL of the sync socket on the same origin. */
  get wsUrl(): string {
    return this.baseUrl.replace(/^http/, "ws") + "/ws";
  }

  // ---- auth ----

  async register(c: Credentials, signal?: AbortSignal): Promise<AuthResponse> {
    const r = await this.json<AuthResponse>("POST", "/api/register", c, { auth: false, signal });
    this.token = r.token;
    return r;
  }

  async login(c: Credentials, signal?: AbortSignal): Promise<AuthResponse> {
    const r = await this.json<AuthResponse>("POST", "/api/login", c, { auth: false, signal });
    this.token = r.token;
    return r;
  }

  health(signal?: AbortSignal): Promise<Health> {
    return this.json<Health>("GET", "/api/health", undefined, { auth: false, signal });
  }

  // ---- data ----

  async listThreads(signal?: AbortSignal): Promise<Thread[]> {
    return (await this.json<ThreadList>("GET", "/api/threads", undefined, { signal })).threads;
  }

  /** Pull-based catch-up: every event with seq_id > since. */
  events(since = 0, signal?: AbortSignal): Promise<EventsResponse> {
    return this.json<EventsResponse>("GET", `/api/events?since=${encodeURIComponent(String(since))}`, undefined, {
      signal,
    });
  }

  saveKey(req: SaveKeyRequest, signal?: AbortSignal): Promise<SavedKey> {
    return this.json<SavedKey>("POST", "/api/keys", req, { signal });
  }

  /** Saved keys (BYOK + the virtual nexus key). Never includes secrets. */
  async listKeys(signal?: AbortSignal): Promise<SavedKey[]> {
    return (await this.json<KeyList>("GET", "/api/keys", undefined, { signal })).keys;
  }

  /** Delete one of your keys. Rejects with a 404 NexusError if it does not exist. */
  deleteKey(id: string, signal?: AbortSignal): Promise<DeleteKeyResponse> {
    return this.json<DeleteKeyResponse>("DELETE", `/api/keys/${encodeURIComponent(id)}`, undefined, { signal });
  }

  balance(signal?: AbortSignal): Promise<Balance> {
    return this.json<Balance>("GET", "/api/billing/balance", undefined, { signal });
  }

  /** Masked virtual key (`last4` only), or `null` if the account has none yet (404). */
  async getVirtualKey(signal?: AbortSignal): Promise<VirtualKey | null> {
    try {
      return await this.json<VirtualKey>("GET", "/api/billing/key", undefined, { signal });
    } catch (e) {
      if (e instanceof NexusError && e.status === 404) return null;
      throw e;
    }
  }

  /** Generate or rotate the virtual key. The full secret is in `.key` and is shown only once. */
  rotateVirtualKey(signal?: AbortSignal): Promise<VirtualKey> {
    return this.json<VirtualKey>("POST", "/api/billing/key", undefined, { signal });
  }

  /** Buy credit. NOTE: the hub currently grants credit without verifying payment. */
  checkout(req: CheckoutRequest, signal?: AbortSignal): Promise<CheckoutResponse> {
    return this.json<CheckoutResponse>("POST", "/api/billing/checkout", req, { signal });
  }

  /** Plan and run a sub-agent DAG (synchronous). Progress arrives as sync events on the thread. */
  runAgents(req: AgentRunRequest, signal?: AbortSignal): Promise<AgentRunResponse> {
    return this.json<AgentRunResponse>("POST", "/api/agents/run", req, { signal });
  }

  registerVps(req: RegisterVpsRequest, signal?: AbortSignal): Promise<Vps> {
    return this.json<Vps>("POST", "/api/vps", req, { signal });
  }

  /** The caller's current VPS node, or `null`. */
  async getVps(signal?: AbortSignal): Promise<Vps | null> {
    return (await this.json<VpsResponse>("GET", "/api/vps", undefined, { signal })).node;
  }

  // ---- worker (used by nx_worker) ----

  /** Authenticate with the shared NX_WORKER_TOKEN; stores the returned session token on this client. */
  async workerLogin(req: WorkerLoginRequest, signal?: AbortSignal): Promise<WorkerSession> {
    const r = await this.json<WorkerSession>("POST", "/api/worker/login", req, { auth: false, signal });
    this.token = r.access_token;
    return r;
  }

  /** Long-poll for a task. Resolves `null` on 204 (no work). `wait` seconds, capped at 60 server-side. */
  async workerNextTask(wait = 25, signal?: AbortSignal): Promise<WorkerTask | null> {
    const res = await this.request("GET", `/api/worker/tasks/next?wait=${encodeURIComponent(String(wait))}`, undefined, {
      signal,
    });
    if (res.status === 204) return null;
    return (await res.json()) as WorkerTask;
  }

  async workerEvent(req: WorkerEventRequest, signal?: AbortSignal): Promise<void> {
    await this.request("POST", "/api/worker/events", req, { signal });
  }

  async workerHeartbeat(req: WorkerHeartbeatRequest = {}, signal?: AbortSignal): Promise<void> {
    await this.request("POST", "/api/worker/heartbeat", req, { signal });
  }

  // ---- gateway ----

  /** Non-streaming chat completion. */
  chat(req: ChatReq, signal?: AbortSignal): Promise<ChatCompletion> {
    return this.json<ChatCompletion>("POST", "/v1/chat/completions", { ...req, stream: false }, { signal });
  }

  /**
   * Streaming chat completion. Yields parsed chunks until `[DONE]`.
   * Throws if the connection closes before `[DONE]` (upstream failure).
   */
  async *chatStream(req: ChatReq, signal?: AbortSignal): AsyncGenerator<ChatCompletionChunk, void, void> {
    const res = await this.request("POST", "/v1/chat/completions", { ...req, stream: true }, { signal });
    if (!res.body) throw new NexusError(res.status, "response has no body");
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buf = "";
    let done = false;
    try {
      while (!done) {
        const { value, done: eof } = await reader.read();
        if (eof) break;
        buf += decoder.decode(value, { stream: true });
        let idx: number;
        while ((idx = buf.indexOf("\n")) >= 0) {
          const line = buf.slice(0, idx).replace(/\r$/, "");
          buf = buf.slice(idx + 1);
          const out = parseSseLine(line);
          if (out === DONE) {
            done = true;
            break;
          }
          if (out) yield out;
        }
      }
    } finally {
      reader.cancel().catch(() => undefined);
    }
    if (!done) throw new NexusError(502, "stream ended before [DONE]");
  }

  /** Convenience: concatenated text of a streamed completion. */
  async chatText(req: ChatReq, onDelta?: (text: string) => void, signal?: AbortSignal): Promise<string> {
    let text = "";
    for await (const c of this.chatStream(req, signal)) {
      const t = c.choices[0]?.delta.content;
      if (t) {
        text += t;
        onDelta?.(t);
      }
    }
    return text;
  }

  // ---- internals ----

  private async request(
    method: string,
    path: string,
    body: unknown,
    o: { auth?: boolean; signal?: AbortSignal },
  ): Promise<Response> {
    const headers: Record<string, string> = { Accept: "application/json" };
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (o.auth !== false && this.token) headers["Authorization"] = `Bearer ${this.token}`;
    const res = await this.fetchImpl(this.baseUrl + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: o.signal,
    });
    if (!res.ok) {
      let msg = res.statusText || `HTTP ${res.status}`;
      try {
        const env = (await res.json()) as Partial<ErrorEnvelope>;
        if (env.error?.message) msg = env.error.message;
      } catch {
        /* non-JSON error body */
      }
      throw new NexusError(res.status, msg);
    }
    return res;
  }

  private async json<T>(
    method: string,
    path: string,
    body: unknown,
    o: { auth?: boolean; signal?: AbortSignal },
  ): Promise<T> {
    const res = await this.request(method, path, body, o);
    return (await res.json()) as T;
  }
}

const DONE = Symbol("done");

function parseSseLine(line: string): ChatCompletionChunk | typeof DONE | null {
  if (!line || line.startsWith(":")) return null; // blank line or heartbeat
  if (!line.startsWith("data:")) return null;
  const data = line.slice(5).trim();
  if (data === "[DONE]") return DONE;
  return JSON.parse(data) as ChatCompletionChunk;
}

// ---------------------------------------------------------------------------
// SyncClient: /ws seq_id protocol
// ---------------------------------------------------------------------------

/** Minimal WebSocket surface used by SyncClient (browser/Node 22 global, or `ws`). */
export interface WebSocketLike {
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev: { code?: number }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
  send(data: string): void;
  close(code?: number): void;
}

export interface SyncStore {
  /** Highest durably stored seq_id (0 on first install). */
  lastSeq(): number | Promise<number>;
  /**
   * Persist the event and its seq_id atomically. Called only for events with
   * seq_id above lastSeq(), in strictly increasing order.
   */
  apply(event: SyncEvent): void | Promise<void>;
}

export type SyncStatus = "connecting" | "open" | "closed";

export interface SyncClientOptions {
  client: NexusClient;
  store: SyncStore;
  /**
   * Create a socket. Default: `new WebSocket(url)`. The browser API cannot set
   * headers, so there auth relies on the `nx_session` cookie. In Node pass a
   * factory using `ws` with an Authorization header.
   */
  webSocketFactory?: (url: string, token: string | undefined) => WebSocketLike;
  /** Called after each event has been applied to the store. */
  onEvent?: (event: SyncEvent) => void;
  onStatus?: (status: SyncStatus) => void;
  onError?: (err: unknown) => void;
  /** Default 1000. */
  minBackoffMs?: number;
  /** Default 30000. */
  maxBackoffMs?: number;
}

/**
 * Implements the documented handshake: open, send {last_seq_id}, apply
 * replayed then live events (deduplicated by seq_id), reconnect with
 * exponential backoff (1s doubling to 30s, with jitter).
 */
export class SyncClient {
  private ws: WebSocketLike | undefined;
  private stopped = true;
  private attempt = 0;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private chain: Promise<void> = Promise.resolve();
  private readonly o: SyncClientOptions;

  constructor(o: SyncClientOptions) {
    this.o = o;
  }

  start(): void {
    if (!this.stopped) return;
    this.stopped = false;
    this.connect();
  }

  stop(): void {
    this.stopped = true;
    if (this.timer) clearTimeout(this.timer);
    this.timer = undefined;
    const ws = this.ws;
    this.ws = undefined;
    if (ws) {
      ws.onclose = null;
      ws.close(1000);
    }
    this.o.onStatus?.("closed");
  }

  private connect(): void {
    if (this.stopped) return;
    this.o.onStatus?.("connecting");
    const url = this.o.client.wsUrl;
    const token = this.o.client.getToken();
    let ws: WebSocketLike;
    try {
      if (this.o.webSocketFactory) {
        ws = this.o.webSocketFactory(url, token);
      } else {
        const Ctor = (globalThis as unknown as { WebSocket?: new (u: string) => WebSocketLike }).WebSocket;
        if (!Ctor) throw new Error("No global WebSocket; pass webSocketFactory");
        ws = new Ctor(url);
      }
    } catch (err) {
      this.o.onError?.(err);
      this.scheduleReconnect();
      return;
    }
    this.ws = ws;
    ws.onopen = () => {
      this.attempt = 0;
      this.o.onStatus?.("open");
      Promise.resolve(this.o.store.lastSeq()).then(
        (last_seq_id) => {
          if (this.ws === ws) ws.send(JSON.stringify({ last_seq_id }));
        },
        (err) => this.o.onError?.(err),
      );
    };
    ws.onmessage = (m) => {
      // Serialize applies so ordering and the dedup check stay consistent.
      this.chain = this.chain.then(() => this.handle(m.data)).catch((err) => this.o.onError?.(err));
    };
    ws.onerror = (e) => this.o.onError?.(e);
    ws.onclose = () => {
      if (this.ws === ws) this.ws = undefined;
      this.o.onStatus?.("closed");
      this.scheduleReconnect();
    };
  }

  private async handle(data: unknown): Promise<void> {
    if (typeof data !== "string") return;
    const ev = JSON.parse(data) as SyncEvent;
    if (typeof ev.seq_id !== "number") return;
    if (ev.seq_id <= (await this.o.store.lastSeq())) return; // seq_id is the idempotency key
    await this.o.store.apply(ev);
    this.o.onEvent?.(ev);
  }

  private scheduleReconnect(): void {
    if (this.stopped || this.timer) return;
    const min = this.o.minBackoffMs ?? 1000;
    const max = this.o.maxBackoffMs ?? 30000;
    const base = Math.min(max, min * 2 ** this.attempt++);
    const delay = base / 2 + Math.random() * (base / 2); // jitter
    this.timer = setTimeout(() => {
      this.timer = undefined;
      this.connect();
    }, delay);
  }
}

/** Simple in-memory SyncStore, useful for tests and short-lived processes. */
export class MemorySyncStore implements SyncStore {
  readonly events: SyncEvent[] = [];
  private seq = 0;
  lastSeq(): number {
    return this.seq;
  }
  apply(event: SyncEvent): void {
    this.events.push(event);
    this.seq = event.seq_id;
  }
}
