# Nexus Platform — Lightweight Single-VPS Architecture

> Scope: the legitimate stack only. The CLIProxy consumer-subscription proxying and
> anti-ban/obfuscation pieces are intentionally **excluded**. Revenue = BYOK + resold
> wholesale API keys (OpenRouter-style metered gateway).

## 1. Requirements

**Functional**
- Users sign up on a web panel, buy credits or paste BYOK keys, chat with AI agents.
- Agents can fan out into parallel sub-agents (DAG) and run 24/7.
- Real-time sync across web + Android (Telegram-style), offline-tolerant.
- Optional: user connects their own cheap VPS to run their agents.
- Hybrid RAG memory per user (vector + keyword).

**Non-functional**
- Must run on **one** modest VPS (target: 2 vCPU / 4 GB). Idle footprint small.
- No external DB cluster, no Redis, no Pinecone. Zero per-user cloud DB bill.
- Deployable as a **single Docker container** on Coolify (user preference).
- p95 sync replay < 50 ms; embedding generation local (~$0 API cost).

## 2. High-Level Design

```
                         ┌───────────────────────── Single VPS (Coolify) ─────────────────────────┐
  Web Panel (SvelteKit)  │                                                                          │
  Android (Kotlin/Room)  │   ┌──────────────── nx-hub (single Go binary) ────────────────┐          │
            │            │   │                                                            │          │
            │  WSS/HTTPS │   │  HTTP API ─ auth ─ billing ─ vps-provisioner               │          │
            └────────────┼──▶│  WS sync hub  (seq_id event log replay + live deltas)      │          │
                         │   │  key-gateway  (/v1/chat/completions metered proxy)         │          │
                         │   │  subagent DAG supervisor (goroutines + Ristretto blackbd)  │          │
                         │   │  embedded SvelteKit static assets (go:embed)               │          │
                         │   └───────────┬───────────────────────────┬────────────────────┘          │
                         │               │                           │                               │
                         │        control.db (SQLite)        per-user vault.db (SQLite WAL)           │
                         │     users/billing/keys/nodes      threads, sync_events(seq_id),            │
                         │                                   sqlite-vec(384), FTS5(BM25)              │
                         │                                                                            │
                         │        ONNX runtime: all-MiniLM-L6-v2 int8  (local embeddings, in-proc)    │
                         └────────────────────────────────────────────────────────────────────────────┘
                                            │ outbound only
                                            ▼
                     Upstream LLM providers (OpenAI / Anthropic / OpenRouter / Groq / DeepSeek)
```

One container. TLS terminated by Coolify's Traefik. No sidecars required.

## 3. Component contracts

### nx-hub (Go)
| Module | Responsibility |
| --- | --- |
| `httpapi` | REST: auth, threads, billing, keys, vps, health |
| `sync` | WS hub; clients send `{last_seq_id}`, hub replays `sync_events` then streams deltas |
| `gateway` | OpenAI-compatible `/v1/chat/completions`; routes to BYOK or wholesale key; meters credits |
| `subagent` | Splits a goal into a JSON DAG; runs nodes as goroutines; shares state via Ristretto |
| `rag` | hybrid search: sqlite-vec KNN + FTS5 BM25 → Reciprocal Rank Fusion |
| `embed` | ONNX MiniLM int8, in-process, batched |
| `provisioner` | SSH into user VPS, docker-run the node image (opt-in, non-obfuscated) |
| `store` | SQLite access: control.db + per-user vault.db pool |

### Data model (per-user `vault.db`, WAL)
```sql
PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL;

CREATE TABLE threads(id TEXT PRIMARY KEY, title TEXT, created_at INTEGER);
CREATE TABLE messages(id TEXT PRIMARY KEY, thread_id TEXT, role TEXT,
  content TEXT, created_at INTEGER);
CREATE TABLE sync_events(seq_id INTEGER PRIMARY KEY AUTOINCREMENT,
  thread_id TEXT, kind TEXT, payload TEXT, created_at INTEGER);
CREATE VIRTUAL TABLE vec_chunks USING vec0(embedding float[384]);
CREATE VIRTUAL TABLE fts_chunks USING fts5(chunk_id, body);
CREATE TABLE chunks(id TEXT PRIMARY KEY, thread_id TEXT, body TEXT, created_at INTEGER);
```

### control.db (platform)
```sql
CREATE TABLE users(id TEXT PRIMARY KEY, email TEXT UNIQUE, pw_hash TEXT, created_at INTEGER);
CREATE TABLE credits(user_id TEXT, balance_microusd INTEGER);
CREATE TABLE api_keys(id TEXT PRIMARY KEY, user_id TEXT, kind TEXT, -- 'byok' | 'nexus'
  provider TEXT, enc_secret BLOB, created_at INTEGER);
CREATE TABLE usage(id TEXT PRIMARY KEY, user_id TEXT, model TEXT,
  in_tok INTEGER, out_tok INTEGER, cost_microusd INTEGER, at INTEGER);
CREATE TABLE vps_nodes(id TEXT PRIMARY KEY, user_id TEXT, ip TEXT, status TEXT);
```

## 4. Key flows

**Sync:** every message/tool-call/sub-agent event → append to `sync_events`. Clients store
`last_seen_seq_id`; on connect send it; hub replays `n+1..head` then streams live. Android uses
Room, web uses Dexie/IndexedDB — identical contract.

**Gateway metering:** request → resolve key (BYOK → pass through; Nexus key → wholesale upstream)
→ stream response → count tokens → debit `credits` → write `usage`. Reject at zero balance.

**Sub-agent DAG:** goal → DAG JSON → topological goroutine spawn, bounded by a worker-pool
semaphore (cap concurrency to protect the 4 GB box) → blackboard in Ristretto → results folded
back into the thread as `sync_events`.

## 5. Scale & reliability
- Vertical first. One box handles thousands of idle goroutines (~2 KB each).
- SQLite WAL = thousands of reads/sec; writes serialized per-db → fine for per-user vaults.
- Backups: nightly `sqlite3 .backup` of control.db + vaults to object storage (optional).
- Bound sub-agent concurrency with a global semaphore so a swarm can't OOM the VPS.
- Graceful restart: WS clients reconnect and replay from `last_seq_id` — no lost state.

## 6. Trade-offs / revisit later
| Decision | Why now | Revisit when |
| --- | --- | --- |
| SQLite over Postgres | zero infra, cheap | multi-node writes needed |
| Embed SvelteKit in Go binary | one container | web team wants independent deploys |
| In-proc ONNX embeddings | $0, ~4 ms | embedding volume saturates CPU → sidecar |
| Vertical single VPS | cost, simplicity | sustained >1 box of load → split gateway out |
| Ristretto blackboard (in-mem) | fast, simple | cross-node sub-agents needed → NATS JetStream |
