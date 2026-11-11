# Synus

Synus is a **free** platform for running your own AI agent 24/7. You sign up on the web, add your own
model API key, connect a VPS you own, and chat with your agent in the browser ("make a Tetris-inspired
mobile game"). The agent works on *your* VPS; the hub never calls an LLM itself and never sees your
secrets in plaintext (keys and website logins are sealed in the browser to your VPS's public key).

Status: **being built** (web-only pivot of the former "Nexus" project). The API contract is in
[docs/SYNUS-API.md](docs/SYNUS-API.md).

## Monorepo

```
engine-go/        The hub (Go): auth, threads/messages, agent profile, live sync (WebSocket, seq_id replay),
                  SQLite store. Module github.com/synus/hub, binary cmd/synus-hub.
  internal/
    contracts/    shared types + the split store interfaces (UserStore, EventStore, ThreadStore, RAGStore)
    store/        SQLite (control.db + per-user vault.db), sqlite-vec + FTS5
    sync/         WebSocket seq_id event replay + live deltas
    httpapi/      REST router per docs/SYNUS-API.md + embedded web app
    embed/        local ONNX all-MiniLM-L6-v2 int8 embeddings (kept for chat memory search)
    envcfg/       SYNUS_* env reader (legacy NX_* names still accepted, with a deprecation log)
web-panel/        SvelteKit web app (chat, onboarding, servers, settings)
link/             synus-link: small Go daemon on the user's VPS that connects to the hub and drives the agent
agent/            Synus Agent: our fork of Hermes Agent (MIT), git subtree, installed on each user's VPS
archive/          frozen code, not built (old Android app)
landing/          static landing page
docs/             SYNUS-API.md (contract); ARCHITECTURE/SECURITY are being revised
```

## Dev

```bash
cd engine-go && CGO_ENABLED=1 go run -tags sqlite_fts5 ./cmd/synus-hub   # hub on :8642
cd web-panel && npm install && npm run dev
```

Required env: `SYNUS_TOKEN_SECRET` (>= 32 bytes, base64). See [docs/DEPLOY.md](docs/DEPLOY.md). The old
`NX_*` variable names still work as a fallback but log a deprecation line.

```bash
make test    # go test -race with the sqlite_fts5 tag
make seed    # demo user + sample thread against a running hub
```

## Design docs
- [docs/SYNUS-API.md](docs/SYNUS-API.md) - the API contract (hub, web, node daemon)
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/SECURITY.md](docs/SECURITY.md) - being revised for Synus
