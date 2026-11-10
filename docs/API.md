# Nexus API Reference

The `nx-hub` backend is a single Go binary. It serves three surfaces on one origin:

| Surface | Path prefix | Purpose |
| --- | --- | --- |
| REST | `/api/*` | Auth, threads, sync catch-up, keys, billing, sub-agent runs, VPS, worker |
| OpenAI-compatible gateway | `/v1/chat/completions` | Metered chat completions (JSON or SSE streaming) |
| Sync WebSocket | `/ws` | `seq_id` replay plus live event stream |

The embedded web panel is served at `/` (SPA fallback). TLS is terminated by the Coolify proxy; use `https://` and `wss://` in production.

## Conventions

- Request and response bodies are JSON (`Content-Type: application/json`), UTF-8.
- Request bodies are limited to 1 MiB. Unknown JSON fields are rejected with `400` on every `/api/*` endpoint; `/v1/chat/completions` ignores unknown fields (OpenAI clients send many extras).
- Timestamps: REST responses (`/api/*`) use **Unix seconds** (integers). WebSocket sync frames use **RFC 3339 UTC** strings. All money is integer **micro-USD** (`1_000_000` = US$1.00).
- IDs are opaque strings.

### Authentication

`/api/register` and `/api/login` return a stateless, HMAC-signed session token (30 day TTL). Send it on every other endpoint:

```
Authorization: Bearer <token>
```

For browsers and WebSockets the token is also accepted from the `nx_session` cookie. Tokens are required by `/api/*` (except register, login, health), `/v1/chat/completions` and `/ws`. `GET /api/health` is public.

### Errors

Every error uses the same envelope (OpenAI-compatible, so SDKs parse it):

```json
{ "error": { "message": "invalid session" } }
```

| Status | Meaning |
| --- | --- |
| 400 | Malformed JSON, unknown field, or failed validation |
| 401 | Missing, invalid or expired token (`missing session token`, `invalid session`) |
| 402 | Insufficient credit balance (gateway only) |
| 404 | Unknown resource (for example a key id that is not yours) |
| 409 | Conflict (for example email already registered) |
| 429 | Too many checkouts (more than 20 per hour per user) |
| 500 | Internal error |
| 502 | Upstream LLM provider failure (gateway), payment provider failure (checkout), or planning/run failure (`/api/agents/run`) |
| 503 | Feature not configured (payment gateway, sub-agent supervisor, sync hub, worker login) |

---

## Endpoints

### GET /api/health

Public liveness check.

```bash
curl https://hub.example.com/api/health
```
```json
{ "status": "ok" }
```

### POST /api/register

Create an account and receive a session token. Public.

Request:
```json
{ "email": "ada@example.com", "password": "correct horse battery staple" }
```
Response `201`:
```json
{
  "token": "dXNlcl84ZjJh.c2lnbmF0dXJl",
  "user": { "id": "usr_k3J9xQ2mP0aB", "email": "ada@example.com" }
}
```
The server also sets an `HttpOnly` `nx_session` cookie. Passwords must be at least 8 characters.
Errors: `400` invalid email or password shorter than 8 characters, `409` account already exists.

```bash
curl -X POST https://hub.example.com/api/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"ada@example.com","password":"correct horse battery staple"}'
```

### POST /api/login

Exchange credentials for a session token. Public.

Request:
```json
{ "email": "ada@example.com", "password": "correct horse battery staple" }
```
Response `200`: same shape as register.
```json
{
  "token": "dXNlcl84ZjJh.c2lnbmF0dXJl",
  "user": { "id": "usr_k3J9xQ2mP0aB", "email": "ada@example.com" }
}
```
Errors: `401` invalid email or password.

### GET /api/threads

List the caller's conversation threads, most recently updated first. Threads are derived from the sync log; the title is the first user message (truncated to 60 chars) or `New chat`. Requires auth.

```bash
curl https://hub.example.com/api/threads -H "Authorization: Bearer $TOKEN"
```
Response `200`:
```json
{
  "threads": [
    { "id": "thr_01HZX", "title": "Refactor billing module", "created_at": 1794302000, "updated_at": 1794302400 },
    { "id": "thr_01HZW", "title": "Research: sqlite-vec vs pgvector", "created_at": 1794243941, "updated_at": 1794250000 }
  ]
}
```

### GET /api/events?since=

Pull-based catch-up over the append-only sync log. Returns every event with `seq_id > since`, in ascending order. Use it for one-shot sync (for example a background job on Android) when a WebSocket is not available. Requires auth.

| Query | Type | Default | Description |
| --- | --- | --- | --- |
| `since` | int64 | `0` | Last `seq_id` the client has stored. `0` returns the full log. |

```bash
curl "https://hub.example.com/api/events?since=41" -H "Authorization: Bearer $TOKEN"
```
Response `200`:
```json
{
  "events": [
    {
      "seq_id": 42,
      "thread_id": "thr_01HZX",
      "kind": "message",
      "payload": { "message_id": "msg_9a1", "thread_id": "thr_01HZX", "role": "user", "content": "Plan the migration", "created_at": 1794302005 },
      "created_at": 1794302005
    },
    {
      "seq_id": 43,
      "thread_id": "thr_01HZX",
      "kind": "subagent_delta",
      "payload": { "node_id": "n2", "text": "Reading schema..." },
      "created_at": 1794302006
    }
  ],
  "head_seq_id": 43
}
```
`head_seq_id` is the highest `seq_id` in the response (or `since` if empty). Errors: `400` when `since` is not a non-negative integer.

### POST /api/keys

Store a provider API key (BYOK). The secret is encrypted at rest and is never returned. Requires auth.

Request:
```json
{ "provider": "openrouter", "kind": "byok", "secret": "sk-or-v1-..." }
```
| Field | Description |
| --- | --- |
| `provider` | `openai`, `anthropic`, `openrouter`, `groq`, `deepseek`, ... |
| `kind` | `byok` (your key, passed through, no credit debit) or `nexus` (platform wholesale key, metered) |
| `secret` | Provider API key. Required for `byok`. |

Response `201`:
```json
{ "id": "key_Qm4tR8", "provider": "openrouter", "kind": "byok" }
```
Errors: `400` when `kind` is not `byok` or `nexus`, or `provider` / `secret` is missing.

### GET /api/keys

List the caller's saved keys (BYOK keys and the virtual `nexus` key). Secrets are never returned. Requires auth.

Response `200`:
```json
{ "keys": [ { "id": "key_Qm4tR8", "kind": "byok", "provider": "openrouter" } ] }
```

### DELETE /api/keys/{id}

Delete one of the caller's keys. Deletion is scoped to the caller; an unknown id, or one belonging to another user, returns `404`. Requires auth.

Response `200`:
```json
{ "id": "key_Qm4tR8", "deleted": true }
```

### GET /api/billing/balance

Current credit balance. Requires auth.

```bash
curl https://hub.example.com/api/billing/balance -H "Authorization: Bearer $TOKEN"
```
```json
{ "balance_microusd": 4250000, "balance_usd": 4.25 }
```
The gateway rejects requests with `402` when the balance reaches zero (BYOK requests are not debited).

### GET /api/billing/key

The account's virtual `sk-nexus-...` key, **masked**: only the last four characters are returned. Requires auth.

Response `200`:
```json
{ "last4": "aB3x" }
```
Errors: `404` when the account has no virtual key yet (call `POST /api/billing/key`).

### POST /api/billing/key

Generate (or rotate) the account's virtual key. Any previous `nexus` key is deleted, so the account always has exactly one. The full secret is returned **once**; store it immediately. Requires auth. No request body.

Response `201`:
```json
{ "key": "sk-nexus-Zk3...", "last4": "aB3x", "created_at": 1794302000 }
```

Payments are covered in depth in [PAYMENTS.md](PAYMENTS.md). Prices and credit amounts are fixed server-side; the client never sets them.

### GET /api/billing/gateways

Which payment gateways are enabled on this server. Requires auth.

Response `200`:
```json
{
  "gateways": [
    { "id": "razorpay", "enabled": true, "currency": "INR" },
    { "id": "nowpayments", "enabled": false, "currency": "USD" }
  ],
  "dev_free_credits": false
}
```

### POST /api/billing/checkout

Create a pending order and get a hosted checkout URL. Credit is granted only after the gateway's signed webhook confirms payment. Requires auth.

Request (send `product_id`, or `amount_microusd` without a `product_id`):
```json
{ "product_id": "pack_plus", "gateway": "razorpay" }
```
| Field | Description |
| --- | --- |
| `product_id` | `pack_starter` (pay US$5, get US$5 credit), `pack_plus` (US$20 for US$22), `pack_pro` (US$50 for US$57.50), `pass_lite` (US$10 for US$11), `pass_studio` (US$40 for US$48). Passes are one-time purchases for now; there is no recurring billing. |
| `gateway` | `razorpay` or `nowpayments`. |
| `amount_microusd` | Custom top-up between US$1 and US$1000 (`1000000` to `1000000000`). Only when no `product_id` is sent. |

Response `201`:
```json
{
  "order_id": "ord_Tq8...", "gateway": "razorpay", "status": "pending",
  "checkout_url": "https://rzp.io/i/abc123",
  "credit_microusd": 22000000, "price_minor": 168000, "currency": "INR",
  "product_id": "pack_plus"
}
```
Redirect the buyer to `checkout_url`. `price_minor` is in minor units of `currency` (paise for INR, cents for USD). Poll `GET /api/billing/orders/{id}` or `GET /api/billing/balance` to see when it is paid.

Errors: `400` unknown `product_id` or `amount_microusd` out of range, `429` more than 20 checkouts per hour for the user, `502` the provider rejected or failed the request, `503` the gateway is not configured.

**Dev mode:** with `NX_DEV_FREE_CREDITS=1` and the requested gateway not configured, the call grants credit immediately and returns `200` with `"status": "completed"` plus `granted_microusd`, `balance_microusd` and `balance_usd`. Never enable this in production.

### GET /api/billing/orders

The caller's most recent orders, newest first. Requires auth.

Response `200`:
```json
{
  "orders": [
    {
      "id": "ord_Tq8...", "gateway": "razorpay", "product_id": "pack_plus",
      "status": "paid", "credit_microusd": 22000000, "price_minor": 168000,
      "currency": "INR", "created_at": 1794302000, "paid_at": 1794302090
    }
  ]
}
```
`status` is `pending`, `paid`, `failed` or `expired`. `checkout_url` is included while available; `paid_at` only once paid.

### GET /api/billing/orders/{id}

One order (same shape as the list items). Scoped to the caller; an unknown id, or one belonging to another user, returns `404`. Requires auth.

### POST /api/billing/webhook/{razorpay|nowpayments}

Called by the payment provider, not by clients. **No session token**; authenticity comes from the provider's signature over the raw body (`X-Razorpay-Signature`, HMAC-SHA256; `x-nowpayments-sig`, HMAC-SHA512 over key-sorted JSON).

| Status | Meaning |
| --- | --- |
| 200 | Accepted. Also returned for ignored events and duplicate deliveries. |
| 400 | Malformed payload |
| 401 | Missing or invalid signature |
| 500 | Storage error; the provider retries |

Settlement is idempotent and the amount, currency and provider must match the stored order. See [PAYMENTS.md](PAYMENTS.md).

### POST /api/agents/run

Plan a goal into a sub-agent DAG and run it. The call is synchronous: it returns after the run finishes. Progress is appended to the caller's sync log as `status` and `subagent_delta` events on the returned thread (delivered live over `/ws`). Requires auth.

Request:
```json
{ "goal": "Research sqlite-vec vs pgvector and summarise", "thread_id": "thr_01HZX" }
```
`thread_id` is optional; a new thread id is generated when omitted.

Response `202`:
```json
{ "thread_id": "thr_01HZX", "nodes": 4, "status": "done" }
```
Errors: `400` empty `goal`, `502` planning or run failure (a final `status` event with `error` is still appended after a failed run), `503` no supervisor configured.

### POST /api/vps

Opt-in: register one of your own VPS machines for the provisioner. Requires auth.

Request:
```json
{ "ip": "203.0.113.17", "ssh_port": 22, "ssh_user": "root", "secret": "<root password or private key>" }
```
| Field | Description |
| --- | --- |
| `ip` | Required. |
| `ssh_port` | Optional, 1-65535. Defaults to `22`. |
| `ssh_user` | Optional. |
| `secret` | Required. Root password or private key. Write-only: never echoed back. |

Response `202`:
```json
{ "id": "vps_7Hn2", "ip": "203.0.113.17", "status": "connecting", "created_at": 1794302000 }
```
`status` is one of `connecting`, `deploying`, `activating`, `active`, `error`. **Known gap:** the real provisioner is not implemented; the hub validates, records the node in memory (lost on restart), appends a `status` sync event and acknowledges. The secret is discarded.
Errors: `400` for a missing `ip` or `secret`, or an out-of-range `ssh_port`.

### GET /api/vps

The caller's current node, or `null`. Requires auth.

Response `200`:
```json
{ "node": { "id": "vps_7Hn2", "ip": "203.0.113.17", "status": "connecting", "created_at": 1794302000 } }
```
`node` also carries an optional `detail` string when present.

### Worker endpoints (`/api/worker/*`)

Used by the Python `nx_worker` to long-poll for sub-agent tasks. `login` authenticates with the shared `NX_WORKER_TOKEN`; the other endpoints use the session token it returns. The worker acts as the server-configured `NX_WORKER_USER_ID`; a user id supplied by the worker is never trusted.

**POST /api/worker/login** (public)
```json
{ "token": "<NX_WORKER_TOKEN>", "name": "worker-1" }
```
Response `200`: `{ "access_token": "...", "user_id": "usr_...", "expires_in": 2592000 }`. Errors: `401` bad token, `503` worker login not enabled or worker user not configured.

**GET /api/worker/tasks/next?wait=N** : long-poll (`wait` seconds, default 25, capped at 60). Response `200` with a task, or `204` when there is no work:
```json
{ "id": "task_1", "thread_id": "thr_01HZX", "goal": "...", "model": "openai/gpt-4o-mini", "node_id": "n2", "context": [ { "role": "user", "content": "..." } ] }
```
`thread_id`, `model`, `node_id` and `context` are optional. **Known gap:** the task queue is in memory and nothing enqueues tasks yet (`/api/agents/run` runs the supervisor in-process), so this currently always returns `204`.

**POST /api/worker/events** : report progress or a result. Response `204`.
```json
{ "task_id": "task_1", "thread_id": "thr_01HZX", "node_id": "n2", "kind": "subagent_delta", "payload": { "node_id": "n2", "text": "..." } }
```
`kind` is required: `message`, `tool_call`, `subagent_delta` or `status` (else `400`). `thread_id` defaults to `system`. The event is appended to the worker user's sync log.

**POST /api/worker/heartbeat** : `{ "name": "worker-1", "running": 0 }`. Response `204`.

### POST /v1/chat/completions

OpenAI-compatible chat completions through the metered gateway. Any OpenAI SDK works by pointing `base_url` at `https://hub.example.com/v1` and using the session token as the API key. Requires auth.

Behavior: the key is resolved per provider (BYOK pass-through, or a platform key that is debited), the response is proxied from the upstream, tokens are counted, credits are debited and a usage row is written.

Request:
```json
{
  "model": "anthropic/claude-sonnet-4.5",
  "stream": true,
  "messages": [
    { "role": "system", "content": "You are concise." },
    { "role": "user", "content": "Summarise the sync protocol in one line." }
  ]
}
```
| Field | Type | Description |
| --- | --- | --- |
| `model` | string | Upstream model id. A `provider/` prefix selects the provider. |
| `messages` | array | `role` is `system`, `user` or `assistant`; `content` is a string. |
| `stream` | bool | `true` returns Server-Sent Events. Default `false`. |
| `thread_id` | string | Nexus extension, optional. Attaches the turn to a sync thread; generated when omitted. |

Billing: before calling upstream the hub reserves (debits) a conservative hold, then settles against the real metered cost. A request whose hold cannot be afforded is rejected with `402`. Unknown request fields are ignored.

Non-streaming response `200`:
```json
{
  "id": "chatcmpl-8f2a",
  "object": "chat.completion",
  "created": 1794301200,
  "model": "anthropic/claude-sonnet-4.5",
  "choices": [
    { "index": 0, "message": { "role": "assistant", "content": "Clients send last_seq_id, the hub replays newer events then streams live." }, "finish_reason": "stop" }
  ],
  "usage": { "prompt_tokens": 31, "completion_tokens": 17, "total_tokens": 48 }
}
```

Streaming response (`Content-Type: text/event-stream`):
```
data: {"id":"chatcmpl-8f2a","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"Clients"},"finish_reason":null}]}

data: {"id":"chatcmpl-8f2a","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":" send last_seq_id"},"finish_reason":null}]}

data: {"id":"chatcmpl-8f2a","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":31,"completion_tokens":17,"total_tokens":48}}

data: [DONE]
```
Lines starting with `:` are heartbeats and should be ignored. If the upstream fails mid-stream the connection is closed without `[DONE]`.

```bash
curl -N https://hub.example.com/v1/chat/completions \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"model":"openai/gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"hi"}]}'
```

Errors: `401` bad token, `402` zero balance or insufficient balance for the estimated cost, `400` missing `model` or empty `messages`, `502` upstream error.

### GET /ws

Real-time sync WebSocket. Authenticate with the `Authorization: Bearer` header, or the `nx_session` cookie (the browser WebSocket API cannot set headers). Use `wss://` in production.

#### Protocol

1. Client opens the socket.
2. Within **15 seconds** the client sends one handshake text frame:
   ```json
   { "last_seq_id": 41 }
   ```
   Use `0` on first install. This is the highest `seq_id` the client has durably stored.
3. Server **replays** every stored event with `seq_id > last_seq_id` in ascending order, one JSON frame per event.
4. Server then **streams live** events as they are appended. The connection is registered for live events before replay starts, and duplicates are filtered, so the client sees strictly increasing `seq_id` with no gaps and no repeats.
5. The client only sends the single handshake frame. Further inbound frames are ignored (max frame size 64 KiB). WebSocket ping/pong is handled by the library.

Server frame (a `SyncEvent`):
```json
{
  "seq_id": 44,
  "thread_id": "thr_01HZX",
  "kind": "message",
  "payload": { "message_id": "msg_9a2", "thread_id": "thr_01HZX", "role": "assistant", "content": "Migration plan ready.", "created_at": 1794302009 },
  "created_at": "2026-11-10T09:30:09Z"
}
```
`created_at` here is an RFC 3339 string (REST `/api/events` returns Unix seconds). `payload` is `null` when the event has none.

| `kind` | `payload` |
| --- | --- |
| `message` | `{ "message_id", "thread_id", "role", "content", "created_at" }` where role is `user`, `assistant`, `system` or `subagent` |
| `tool_call` | Tool name, arguments and result |
| `subagent_delta` | Incremental output of a DAG node (`node_id`, `text`) |
| `status` | Thread or agent state change. `/api/agents/run` emits `{ "goal", "nodes", "status": "running" }` then `{ "status": "done" or "error" }` |

#### Client rules

- Persist events and the highest `seq_id` in one transaction (Room on Android, Dexie/IndexedDB on web), then send that value as `last_seq_id` on the next connect.
- On disconnect, reconnect with exponential backoff (1 s doubling to 30 s, with jitter) and repeat the handshake. Nothing is lost across a server restart.
- Treat `seq_id` as the idempotency key; ignore any event with `seq_id` at or below your stored value.
- Close codes: `1000` normal; `1011` server error (reconnect). A `401` on upgrade means the token expired; log in again.

JavaScript example:
```js
const ws = new WebSocket("wss://hub.example.com/ws");
ws.onopen = () => ws.send(JSON.stringify({ last_seq_id: store.lastSeq() }));
ws.onmessage = (m) => {
  const ev = JSON.parse(m.data);
  if (ev.seq_id > store.lastSeq()) store.apply(ev); // persists event + seq_id atomically
};
ws.onclose = () => scheduleReconnect();
```
