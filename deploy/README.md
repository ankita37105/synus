# deploy/ — shipping synus-hub

These notes cover the deploy artifacts at the repo root. For the full,
step-by-step Coolify walkthrough (master key, backups, worker), see
[`docs/DEPLOY.md`](../docs/DEPLOY.md). This file is the quick reference for the
files themselves.

## What's here

| File | Purpose |
| --- | --- |
| `Dockerfile` | Multi-stage build: SvelteKit web app → static assets → embedded into the Go `synus-hub` binary → slim Debian runtime. One image, port `8642`, data in `/data`. |
| `docker-compose.yml` | One service (`synus-hub`) + one named volume (`synus-data`). All a single VPS needs. |
| `.env` | Not in git — create it (see docs/DEPLOY.md); holds `SYNUS_ADDR`, `SYNUS_DATA_DIR`, `SYNUS_TOKEN_SECRET`. |
| `.dockerignore` | Trims the build context to `web-panel/` + `engine-go/`. |

## How the image is built

Three stages, so the final image carries only the binary and CA certs:

1. **web** (`node:20`) runs `npm run build` → `web-panel/build/` (adapter-static,
   SPA fallback `index.html`).
2. **build** (`golang:1.23-bookworm`) copies those assets into
   `engine-go/internal/httpapi/webdist/` — the directory consumed by
   `//go:embed all:webdist` — then builds with `CGO_ENABLED=1` (required by
   `mattn/go-sqlite3`), `-trimpath -ldflags="-s -w"`.
3. **runtime** (`debian:bookworm-slim`) adds only `ca-certificates`, a non-root
   `synus` user, and `/data` as a volume. `bookworm` on both build and runtime so
   the CGO/glibc linkage matches.

The web assets land in the binary, so there is no separate web container and no
asset directory to mount.

## Run it locally

```sh
# create .env with the variables listed in docs/DEPLOY.md
# .env must contain SYNUS_TOKEN_SECRET (compose refuses to start without it)
docker compose up -d --build
curl -s http://localhost:8642/api/health
```

The web panel, the OpenAI-compatible gateway (`/v1/chat/completions`) and the
sync WebSocket (`/ws`) are all served from `:8642`.

## Coolify (single VPS)

- **Build Pack:** Dockerfile (context = repo root) or Docker Compose — either
  produces the one `synus-hub` service.
- **Exposed port:** `8642` (must equal the port in `SYNUS_ADDR`). Traefik
  terminates TLS and passes WebSockets/SSE through with no extra config.
- **Volume:** mount `/data` (the compose volume is `synus-data`). Required — it
  holds `control.db` and the per-user vaults.
- **Env:** set `SYNUS_TOKEN_SECRET` (required)
  resell credits). Leave `SYNUS_ADDR` / `SYNUS_DATA_DIR` at their defaults.
- **Health check:** `GET /api/health` on `8642`.
- **Replicas:** one. SQLite WAL is single-writer per file — scale the box up,
  not out.

## Footprint

Idle well under ~200 MB RAM; cap the service around 1 vCPU / 1–1.5 GB in
Coolify's resource limits and the target 2 vCPU / 4 GB VPS has room left for the
optional Python worker (`worker/`, connects outbound only — see
`docs/DEPLOY.md` §7).

## Optional: local ONNX embeddings

The hub boots with a zero-dependency hash-embedding fallback, so **nothing extra
is needed** for RAG to work. To enable the higher-quality in-process ONNX
MiniLM path later, mount the model + `vocab.txt` and the onnxruntime shared
library into the container and point the hub at them — it stays optional and is
intentionally left out of the base image to keep it light. Likewise the
`sqlite-vec` extension is loaded at runtime if present and otherwise degrades to
FTS5 keyword search.
