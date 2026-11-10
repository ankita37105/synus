/**
 * Wire types. Field names follow docs/API.md (snake_case JSON). Domain shapes
 * mirror engine-go/internal/contracts/contracts.go (User, Thread, Message,
 * SyncEvent, Usage, APIKey).
 */

/** RFC 3339 UTC timestamp (used by WebSocket sync frames). */
export type Timestamp = string;

/** Unix seconds (used by REST `/api/*` responses). */
export type UnixSeconds = number;

/** Integer micro-USD (1_000_000 = US$1.00). */
export type MicroUSD = number;

export interface User {
  id: string;
  email: string;
}

export interface AuthResponse {
  token: string;
  user: User;
}

export interface Credentials {
  email: string;
  password: string;
}

export interface Thread {
  id: string;
  title: string;
  created_at: UnixSeconds;
  updated_at: UnixSeconds;
}

export interface ThreadList {
  threads: Thread[];
}

export type MessageRole = "user" | "assistant" | "system" | "subagent";

export interface MessagePayload {
  message_id: string;
  thread_id?: string;
  role: MessageRole;
  content: string;
  /** Unix seconds. */
  created_at?: UnixSeconds;
}

export interface SubagentDeltaPayload {
  node_id: string;
  text: string;
}

export type SyncEventKind = "message" | "tool_call" | "subagent_delta" | "status";

interface SyncEventBase<K extends SyncEventKind, P> {
  seq_id: number;
  thread_id: string;
  kind: K;
  /** `null` when the event has none. */
  payload: P | null;
  /** Unix seconds from `GET /api/events`; RFC 3339 string in WebSocket frames. */
  created_at: UnixSeconds | Timestamp;
}

/**
 * ASSUMPTION: tool_call payload is documented only as "tool name, arguments
 * and result"; the field names below are guesses and all optional.
 */
export interface ToolCallPayload {
  name?: string;
  arguments?: unknown;
  result?: unknown;
  [key: string]: unknown;
}

/**
 * `/api/agents/run` emits `{goal, nodes, status: "running"}` then
 * `{status: "done" | "error"}`; `/api/vps` emits `{node_id, ip, status}`.
 */
export interface StatusPayload {
  status?: string;
  goal?: string;
  nodes?: number;
  node_id?: string;
  ip?: string;
  [key: string]: unknown;
}

export type SyncEvent =
  | SyncEventBase<"message", MessagePayload>
  | SyncEventBase<"tool_call", ToolCallPayload>
  | SyncEventBase<"subagent_delta", SubagentDeltaPayload>
  | SyncEventBase<"status", StatusPayload>;

export interface EventsResponse {
  events: SyncEvent[];
  /** Highest seq_id in the response, or `since` if empty. */
  head_seq_id: number;
}

export type KeyKind = "byok" | "nexus";

export interface SaveKeyRequest {
  /** `openai`, `anthropic`, `openrouter`, `groq`, `deepseek`, ... */
  provider: string;
  kind: KeyKind;
  /** Provider API key. Required for `byok`. */
  secret?: string;
}

/** A saved key (identity + routing only; the secret is never returned). */
export interface SavedKey {
  id: string;
  provider: string;
  kind: KeyKind;
}

export interface KeyList {
  keys: SavedKey[];
}

export interface DeleteKeyResponse {
  id: string;
  deleted: boolean;
}

/** `GET /api/billing/key` returns only `last4`; `POST` also returns `key` once. */
export interface VirtualKey {
  /** Full `sk-nexus-` secret. Present only on rotate; shown once. */
  key?: string;
  last4: string;
  created_at?: UnixSeconds;
}

export interface CheckoutRequest {
  /** `pack_starter`, `pack_plus`, `pack_pro`, `pass_lite` or `pass_studio`. */
  product_id?: string;
  /** Label only; defaults to `razorpay` server-side. */
  gateway?: string;
  /** Explicit top-up, used when `product_id` is not a known pack. */
  amount_microusd?: MicroUSD;
}

/** NOTE: credit is granted immediately; payment is not yet verified server-side. */
export interface CheckoutResponse {
  order_id: string;
  gateway: string;
  status: string;
  granted_microusd: MicroUSD;
  balance_microusd: MicroUSD;
  balance_usd: number;
  product_id?: string;
  verification_note?: string;
}

export interface AgentRunRequest {
  goal: string;
  /** Optional; generated when omitted. */
  thread_id?: string;
}

export interface AgentRunResponse {
  thread_id: string;
  nodes: number;
  status: "done" | "error";
}

export interface Balance {
  balance_microusd: MicroUSD;
  balance_usd: number;
}

export interface RegisterVpsRequest {
  ip: string;
  /** Defaults to 22 server-side. */
  ssh_port?: number;
  ssh_user?: string;
  /** Root password or private key. Write-only; never echoed back. */
  secret: string;
}

export type VpsStatus = "connecting" | "deploying" | "activating" | "active" | "error";

export interface Vps {
  id: string;
  ip: string;
  status: VpsStatus;
  detail?: string;
  created_at: UnixSeconds;
}

export interface VpsResponse {
  node: Vps | null;
}

// ---- worker surface (used by nx_worker) ----

export interface WorkerLoginRequest {
  /** The shared NX_WORKER_TOKEN. */
  token: string;
  name?: string;
}

export interface WorkerSession {
  access_token: string;
  user_id: string;
  /** Seconds. */
  expires_in: number;
}

export interface WorkerTask {
  id: string;
  thread_id?: string;
  goal: string;
  model?: string;
  node_id?: string;
  context?: ChatMessage[];
}

export type WorkerEventKind = "message" | "tool_call" | "subagent_delta" | "status";

export interface WorkerEventRequest {
  task_id?: string;
  thread_id?: string;
  node_id?: string;
  kind: WorkerEventKind;
  payload?: unknown;
}

export interface WorkerHeartbeatRequest {
  name?: string;
  running?: number;
}

export interface Health {
  status: string;
}

// ---- OpenAI-compatible gateway ----

export interface ChatMessage {
  role: "system" | "user" | "assistant";
  content: string;
}

export interface ChatCompletionRequest {
  /** Upstream model id; a `provider/` prefix selects the provider. */
  model: string;
  messages: ChatMessage[];
  stream?: boolean;
  /** Nexus extension: attach the turn to a sync thread (generated when omitted). */
  thread_id?: string;
}

export interface ChatUsage {
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
}

export interface ChatCompletion {
  id: string;
  object: "chat.completion";
  created: number;
  model: string;
  choices: Array<{
    index: number;
    message: { role: "assistant"; content: string };
    finish_reason: string | null;
  }>;
  usage?: ChatUsage;
}

export interface ChatCompletionChunk {
  id: string;
  object: "chat.completion.chunk";
  created?: number; // ASSUMPTION: absent in the documented stream examples
  model?: string; // ASSUMPTION: absent in the documented stream examples
  choices: Array<{
    index: number;
    delta: { role?: string; content?: string };
    finish_reason: string | null;
  }>;
  usage?: ChatUsage;
}

/** Error envelope: `{ "error": { "message": "..." } }`. */
export interface ErrorEnvelope {
  error: { message: string };
}
