# Nexus Platform

Universal AI overlay + Telegram-style web panel + 24/7 cloud-agent platform, built to run
cheaply on a single VPS. Users bring their own API keys (BYOK) or buy metered credits routed
through a wholesale gateway.

> **Scope:** legitimate stack only. Consumer-subscription proxying (CLIProxy) and the
> anti-ban / obfuscation layer are intentionally excluded.

## Monorepo

```
engine-go/      Go backend: sync hub, metered LLM gateway, sub-agent DAG, SQLite store
  cmd/nx-hub/   single binary entrypoint
  internal/
    contracts/  shared types + interfaces (the seams between modules)
    store/       SQLite (control.db + per-user vault.db), sqlite-vec + FTS5
    sync/        WebSocket seq_id event replay + live deltas
    gateway/     OpenAI-compatible /v1/chat/completions, metered BYOK/wholesale routing
    subagent/    goal → DAG → bounded goroutine supervisor
    rag/         hybrid search (vector + BM25, RRF)
    embed/       local ONNX all-MiniLM-L6-v2 int8 embeddings
    httpapi/     REST router (auth, threads, billing, keys, vps)
web-panel/      SvelteKit + Tailwind: chat, connections, vps, billing
android-app/    native Kotlin + Jetpack Compose: floating dot, PROCESS_TEXT, share target
docs/           ARCHITECTURE.md, DESIGN-SYSTEM.md
```

## Design docs
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — lightweight single-VPS architecture
- [docs/DESIGN-SYSTEM.md](docs/DESIGN-SYSTEM.md) — tokens + core components

## Dev

```bash
cd engine-go && go run ./cmd/nx-hub   # backend on :8642
cd web-panel  && npm install && npm run dev
```
