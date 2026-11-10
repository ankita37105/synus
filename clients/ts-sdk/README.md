# @nexus/sdk

Standalone, dependency-free TypeScript client for the Nexus `nx-hub` API (`docs/API.md`). Uses `fetch` (Node 18+, browsers); no imports from `web-panel`.

```ts
import { NexusClient, SyncClient, MemorySyncStore } from "@nexus/sdk";

const nx = new NexusClient({ baseUrl: "https://hub.example.com" });
await nx.login({ email: "ada@example.com", password: "..." }); // stores the token

console.log(await nx.listThreads());
console.log((await nx.balance()).balance_usd);

// Gateway (OpenAI-compatible)
for await (const chunk of nx.chatStream({
  model: "openai/gpt-4o-mini",
  messages: [{ role: "user", content: "hi" }],
})) process.stdout.write(chunk.choices[0]?.delta.content ?? "");

// Pull catch-up
const { events, head_seq_id } = await nx.events(41);
```

Errors throw `NexusError` (`status`, `message` from the `{error:{message}}` envelope).

## Realtime sync

`SyncClient` implements the `/ws` protocol: it sends `{last_seq_id}` after open, applies replayed then live events (ignoring any `seq_id` at or below `store.lastSeq()`), and reconnects with 1s-to-30s jittered exponential backoff.

```ts
const store = new MemorySyncStore(); // implement SyncStore with Dexie/SQLite in real apps
const sync = new SyncClient({ client: nx, store, onEvent: (e) => console.log(e.kind, e.seq_id) });
sync.start();
```

`store.apply` must persist the event and its `seq_id` atomically. Browsers cannot set WebSocket headers, so rely on the `nx_session` cookie there; in Node pass `webSocketFactory` (for example using `ws` with an `Authorization: Bearer` header).

## Assumptions

- `tool_call` and `status` payload field names are undocumented; typed loosely (`name`, `arguments`, `result`, `state` are guesses, all optional).
- Streaming chunks may omit `created`/`model` (as in the doc examples).
- A 401 on WebSocket upgrade is not visible through the socket API; use a REST call (`nx.events()`) to detect token expiry.
