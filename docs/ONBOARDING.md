# Nexus Onboarding

A 30-minute tour for new contributors. For rules and PR workflow see
[CONTRIBUTING.md](CONTRIBUTING.md).

## 1. What Nexus is

An AI overlay + Telegram-style web panel + 24/7 agent platform that runs on one modest VPS.
Users bring their own API keys (BYOK) or buy metered credits through a wholesale gateway.
Everything ships as a single Go binary (`nx-hub`) with the web panel embedded and SQLite for
storage. A separate outbound-only Python worker runs browser / code / cron tasks.

Read in this order:

1. [ARCHITECTURE.md](ARCHITECTURE.md) - requirements, diagram, module contracts
2. [API.md](API.md) (and [openapi.yaml](openapi.yaml)) - what clients can call
3. [SECURITY.md](SECURITY.md) - threat model; skim before touching sensitive areas
4. [DEPLOY.md](DEPLOY.md) - production on Coolify
5. [DESIGN-SYSTEM.md](DESIGN-SYSTEM.md) - when working on UI

## 2. Monorepo layout

```
engine-go/        nx-hub (Go 1.23)
  cmd/nx-hub/       main.go: config from env, wires modules together
  internal/
    contracts/      shared types + interfaces (the seam)
    store/          SQLite: control.db + per-user vault.db, crypto, RAG storage
    sync/           WebSocket hub: seq_id replay + live deltas
    gateway/        OpenAI-compatible /v1/chat/completions, OpenAI/Anthropic upstreams, pricing, SSE
    subagent/       goal -> DAG -> bounded goroutine supervisor, blackboard, events
    embed/          local ONNX MiniLM embeddings + tokenizer
    httpapi/        REST router, auth, handlers, chat, embedded webdist
web-panel/        SvelteKit + Tailwind panel (src/routes, src/lib)
android-app/      Kotlin + Jetpack Compose client
worker/           nx_worker: Python task runner
  nx_worker/        config.py, client.py, loop.py, skills.py, tools/{browser,codeexec,cron}.py
  tests/            pytest suite
  examples/         skills and cron job examples
clients/python-sdk/ nexus_client: typed sync + async client for the hub API
landing/          static marketing page (index.html, styles.css, assets/logo.svg)
docs/             design, API, security, deploy docs
scripts/          dev.sh, seed.sh, genkey.sh, backup.sh
Makefile          dev / build / seed / backup / key / docker targets
.github/workflows/ci.yml  CI for engine-go, web-panel, worker, android
```

Some modules named in ARCHITECTURE.md (`rag`, `provisioner`) may not exist as directories
yet; the filesystem is the source of truth for what is built.

## 3. The contracts package is the seam

`engine-go/internal/contracts/contracts.go` holds the domain types and the five interfaces
the hub is built from:

| Interface | Role |
| --- | --- |
| `Store` | persistence (control.db, per-user vaults, sync event log) |
| `Embedder` | text -> vectors |
| `Gateway` | metered chat completions (BYOK or wholesale) |
| `Supervisor` | runs a `DAG` of `DAGNode`s |
| `Hub` | WebSocket fan-out of `SyncEvent`s |

Modules depend on `contracts`, not on each other, and `cmd/nx-hub/main.go` connects them. This
is also why clients stay in sync: `docs/API.md` and `contracts.go` are the reference for
`web-panel`, `android-app`, `clients/python-sdk`, and `worker`. If you change one, change the
others in the same PR.

## 4. Run it locally

Prerequisites: Go 1.23 with cgo (SQLite), Node 20, `curl`. A POSIX shell is required for the
scripts (on Windows use Git Bash or WSL).

```sh
make dev
```

`scripts/dev.sh`:
- creates `.dev-data/` (override with `NX_DATA_DIR`),
- generates `.dev-data/master.key` via `scripts/genkey.sh` unless `NX_MASTER_KEY` is set,
- runs `go run ./cmd/nx-hub` in `engine-go/` with `NX_ADDR` (the script defaults it to `:8080`),
- runs `npm install` if needed, then `npm run dev` (Vite) in `web-panel/` on
  http://localhost:5173, which proxies `/api`, `/v1`, and `/ws` to the engine,
- stops both on Ctrl-C or if either exits.

Note: with no `NX_ADDR`, the engine itself defaults to `:8642` (`cmd/nx-hub/main.go`), while
`dev.sh` sets `:8080`, and the root README mentions `:8642`. Use whichever port you started.

Engine environment variables read in `main.go`: `NX_ADDR`, `NX_DATA_DIR`, `NX_MASTER_KEY`
(base64, 32 bytes; losing it makes stored keys unrecoverable), `NX_WHOLESALE_KEY` (optional
upstream key for credit-metered traffic).

Seed demo data once the engine is up:

```sh
make seed     # demo@nexus.local / demo-password-123, $10 credits, a sample thread
```

Overridable with `NX_API`, `SEED_EMAIL`, `SEED_PASSWORD`, `SEED_CREDITS_USD`.

Smoke check: `curl http://localhost:8080/api/health`.

Other targets: `make key` (new master key), `make build` (panel build, then
`bin/nx-hub`), `make backup` (needs `sqlite3`; keeps `NX_BACKUP_KEEP` backups, default 7),
`make docker` (needs the root `Dockerfile`).

Per-component loops:

```sh
cd engine-go && go test ./... && go vet ./...
cd web-panel && npm run check
```

## 5. Run the worker

The worker pulls tasks from the hub; it needs a hub URL and a worker token.

```sh
cd worker
python -m venv .venv && . .venv/bin/activate      # Windows: .venv\Scripts\activate
pip install -r requirements.txt
pip install -e .
playwright install chromium
export NX_HUB_URL=http://localhost:8080
export NX_WORKER_TOKEN=...                         # see worker/.env.example
python -m nx_worker
```

Flow: `POST /api/worker/login` -> long-poll `GET /api/worker/tasks/next` -> post results to
`POST /api/worker/events`, with periodic `POST /api/worker/heartbeat`. Settings
(`NX_WORKER_NAME`, `NX_DEFAULT_MODEL`, `NX_MAX_CONCURRENCY`, timeouts, backoff, log level) are
documented in `worker/.env.example` and parsed in `worker/nx_worker/config.py`. Keep
`NX_MAX_CONCURRENCY` at 1-2 on small machines. More in `worker/README.md`.

Tests and lint:

```sh
cd worker && pytest -q && ruff check .      # integration tests: pytest -m integration
```

Assumption to verify: the `/api/worker/*` endpoints are described in `worker/README.md` but
are not in the endpoint list of `docs/API.md` at the time of writing, so confirm in the
engine that they exist before relying on an end-to-end run.

## 6. Python SDK

```sh
cd clients/python-sdk && pip install -e .
```

`NexusClient` / `AsyncNexusClient` cover register/login, threads, events, keys, balance, and
chat (including streaming). See `clients/python-sdk/README.md`.

## 7. Where to start

- Small first change: fix a doc inaccuracy, or add a worker example under `worker/examples/`.
- Backend: pick an endpoint in `docs/API.md`, find its handler in `internal/httpapi/`, and add
  a test.
- Frontend: routes are in `web-panel/src/routes`; shared pieces in `web-panel/src/lib`.
- Security work: see the prioritized list in SECURITY.md section 9.

## 8. Conventions in one paragraph

Lightweight first; `gofmt`/`go vet`, `svelte-check`, and `ruff` clean; depend on `contracts`
rather than sibling packages; never commit secrets; update docs with behavior; keep out of
scope features (CLIProxy, anti-ban/obfuscation) out. Details in CONTRIBUTING.md.
