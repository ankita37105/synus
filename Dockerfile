# syntax=docker/dockerfile:1

# Synus hub (synus-hub) — single-container image for a modest VPS (Coolify-friendly).
#
# The hub ships as ONE binary: the SvelteKit web app is built to static assets
# and embedded into the Go binary via go:embed. SQLite is the default datastore;
# Postgres (DATABASE_URL) and Valkey (VALKEY_URL) are optional and selected at
# runtime, the same image serves both. The hub never calls LLMs itself; agents
# run on the users' own VPSes (see docs/SYNUS-API.md).
#
# Build context must be the repo root:   docker build -t synus-hub:latest .

# ---------------------------------------------------------------------------
# Stage 1 — build the SvelteKit web app to static assets (adapter-static).
# Output lands in /web/build and is copied into the Go embed dir in stage 2.
# ---------------------------------------------------------------------------
FROM node:20-bookworm-slim AS web
WORKDIR /web

# Manifests first for layer caching. There is no committed lockfile yet, so
# fall back to `npm install` when `npm ci` has nothing to work from.
COPY web-panel/package.json web-panel/package-lock.json* ./
RUN npm ci --no-audit --no-fund 2>/dev/null || npm install --no-audit --no-fund

# Then the sources, and build. `npm run build` -> vite build -> ./build.
COPY web-panel/ ./
RUN npm run build

# ---------------------------------------------------------------------------
# Stage 2 — build the synus-hub Go binary with CGO on (required by go-sqlite3),
# embedding the web assets produced in stage 1.
# bookworm toolchain so the resulting glibc dynamic links match the slim
# runtime image below.
# ---------------------------------------------------------------------------
# Must be >= the `go` directive in engine-go/go.mod (1.26.0).
FROM golang:1.26-bookworm AS build
WORKDIR /src/engine-go

# Module graph first so dependency download caches independently of source.
COPY engine-go/go.mod engine-go/go.sum* ./
RUN go mod download

# Hub sources.
COPY engine-go/ ./

# Drop the built web app into the //go:embed all:webdist directory so the
# binary serves the SPA from the same origin. The dir already holds a
# placeholder; these files add index.html + assets that webHandler() mounts.
COPY --from=web /web/build/ ./internal/httpapi/webdist/

# CGO on for github.com/mattn/go-sqlite3. Trim paths and strip symbols to keep
# the binary small. -tags sqlite_fts5 is REQUIRED: the vault schema uses FTS5.
ENV CGO_ENABLED=1 GOOS=linux
ARG HUB_VERSION=
# Coolify passes the deployed git commit as SOURCE_COMMIT; use it when no explicit version is given.
ARG SOURCE_COMMIT=
RUN go build -tags sqlite_fts5 -trimpath \
    -ldflags="-s -w -X github.com/synus/hub/internal/httpapi.Version=$(v="${HUB_VERSION:-${SOURCE_COMMIT:-dev}}"; echo "${v}" | cut -c1-12)" \
    -o /out/synus-hub ./cmd/synus-hub

# ---------------------------------------------------------------------------
# Stage 3 — slim runtime. Just the binary + CA certs. Runs as a non-root user;
# /data is the only writable state.
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

# Non-root runtime user; owns the data volume.
RUN useradd --uid 10001 --create-home --shell /usr/sbin/nologin synus \
    && mkdir -p /data/bundles && chown -R synus:synus /data

COPY --from=build /out/synus-hub /usr/local/bin/synus-hub
# Node bootstrap script served at /install.sh (the hub reads this path by default).
COPY deploy/node/install.sh /app/deploy/node/install.sh
# Signed release built into the image (made by scripts/release/sign_local.sh, see
# releases/README.md). The hub serves it whenever /data/bundles has no release of its own,
# so server connections work right after deploy. Files in the bundles volume win.
COPY releases/current/ /app/releases/

USER synus
WORKDIR /data

# Defaults for a Coolify/Traefik deploy (the hub sits behind one reverse proxy),
# so none of these need to be set in Coolify. If the container port is exposed
# directly to the internet, set SYNUS_TRUST_PROXY= (empty).
ENV SYNUS_ADDR=:8642 \
    SYNUS_DATA_DIR=/data \
    SYNUS_BUNDLE_DIR=/data/bundles \
    SYNUS_BUILTIN_BUNDLE_DIR=/app/releases \
    SYNUS_TRUST_PROXY=1

EXPOSE 8642
VOLUME ["/data"]

# HTTP probe on /api/health. curl is installed above because Coolify's own
# health check also runs curl/wget inside the container.
# sqlite-vec is optional: the hub runs without it (vec0 index is skipped). To
# enable vector search, mount a loadable build and set SQLITE_VEC_PATH, e.g.
# SQLITE_VEC_PATH=/data/ext/vec0.so (see docker-compose.yml).
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8642/api/health || exit 1

ENTRYPOINT ["/usr/local/bin/synus-hub"]
