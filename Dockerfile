# syntax=docker/dockerfile:1

# Synus hub (synus-hub) — single-container image for a modest VPS (Coolify-friendly).
#
# The hub ships as ONE binary: the SvelteKit web app is built to static assets
# and embedded into the Go binary via go:embed. SQLite is the default datastore;
# Postgres (DATABASE_URL) and Valkey (VALKEY_URL) are optional and selected at
# runtime, the same image serves both. The hub never calls LLMs itself; agents
# run on the users' own VPSes (see docs/SYNUS-API.md).
#
# The image also builds the node artifacts it serves to connected servers
# (docs/SYNUS-API.md, "Updates v3"), so nothing release-shaped lives in git:
#   bundle   synus-agent-<version>.tar.gz   from agent/ (agent/scripts/synus/build_bundle.sh)
#   link     synus-link-linux-{amd64,arm64} from link/
#   release  /app/releases/manifest.json + install.sh (scripts/release/write_manifest.sh)
#
# Node versions come from the CONTENT of their sources, not from the commit, so a
# deploy that only changes the web panel or the hub ships no new agent or link
# version and no node re-installs or restarts:
#   agent version = <agent/SYNUS_VERSION>+<first 12 hex of the agent/ content hash>
#   link version  = <link/internal/config Version>+<first 12 hex of the link/ content hash>
# A content hash is sha256 over "sha256sum <file>" lines of every source file, sorted
# by path (LC_ALL=C), so it is the same on every build of the same files.
# The hub binary itself still carries the commit (HUB_VERSION / SOURCE_COMMIT).
#
# Build context must be the repo root:   docker build -t synus-hub:latest .
# Local dry run of the node artifacts:   scripts/release/build_local.sh --out DIR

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
# Version: HUB_VERSION, else the first 12 chars of SOURCE_COMMIT, else (Coolify's "Include Source
# Commit in Build" off, and .dockerignore drops .git) "build-<12 hex of a hash over the hub sources>".
RUN set -eu; \
    V="${HUB_VERSION:-}"; \
    if [ -z "$V" ]; then V="$(printf '%s' "${SOURCE_COMMIT}" | cut -c1-12)"; fi; \
    if [ -z "$V" ]; then V="build-$(find . -type f -not -path './internal/httpapi/webdist/*' -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -c1-12)"; fi; \
    echo "hub version: ${V}"; \
    go build -tags sqlite_fts5 -trimpath \
    -ldflags "-s -w -X github.com/synus/hub/internal/httpapi.Version=${V} -X github.com/synus/hub/internal/httpapi.Commit=${SOURCE_COMMIT} -X github.com/synus/hub/internal/httpapi.BuildTime=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    -o /out/synus-hub ./cmd/synus-hub

# ---------------------------------------------------------------------------
# Stage 3 — build the Synus Agent bundle. The script reads SYNUS_VERSION, lists
# files with `git ls-files`, and the build context has no .git, so a throwaway
# repo is created here. `git add` needs no identity and nothing is committed.
# The script names the tarball from SYNUS_VERSION alone; this stage then renames
# it to carry the full <version> (with "+<commit or sha>"). The bundle's sha256 is
# computed before the rename, so the rename does not change it.
# Output: /out/release/synus-agent-<version>.tar.gz and /out/VERSION.
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim AS bundle
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
# bash/git/tar/gzip/coreutils are what build_bundle.sh needs. diffutils (cmp), grep and sed are
# also called by it; they are in the base system already, listed so the stage does not rely on that.
RUN apt-get update \
    && apt-get install -y --no-install-recommends bash git tar gzip coreutils diffutils grep sed \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src/agent
COPY agent/ ./
# No SOURCE_COMMIT here on purpose: the version must not change when only other parts change.
# The content id covers exactly the files that ship in the bundle (build_bundle.sh --id), so a
# change to agent tests/docs/CI that the bundle drops gives the same version and no fleet update.
RUN set -eux; \
    git init -q; \
    git add -A; \
    SYNUS_VER="$(tr -d '[:space:]' < SYNUS_VERSION)"; \
    ID="$(bash scripts/synus/build_bundle.sh --id)"; \
    printf '%s' "${ID}" | grep -Eqx '[0-9a-f]{12}'; \
    bash scripts/synus/build_bundle.sh --out /out/raw; \
    RAW="/out/raw/synus-agent-${SYNUS_VER}.tar.gz"; \
    VERSION="${SYNUS_VER}+${ID}"; \
    mkdir -p /out/release; \
    mv "${RAW}" "/out/release/synus-agent-${VERSION}.tar.gz"; \
    printf '%s\n' "${VERSION}" > /out/VERSION; \
    cat /out/VERSION; ls -l /out/release

# ---------------------------------------------------------------------------
# Stage 4 — build synus-link (the node daemon) for linux amd64 and arm64.
# Static binaries (CGO off). The link has its own version (see the top of this
# file), independent of the agent's. Output: the binaries and /out/LINK_VERSION.
# ---------------------------------------------------------------------------
FROM golang:1.26-bookworm AS link
WORKDIR /src/link

COPY link/go.mod link/go.sum* ./
RUN go mod download

COPY link/ ./
RUN set -eu; \
    BASE="$(sed -n 's/^var Version = "\([^"]*\)".*/\1/p' internal/config/config.go | head -n1)"; \
    BASE="${BASE:-0.0.0}"; \
    ID="$(find . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -c1-12)"; \
    VERSION="${BASE}+${ID}"; \
    mkdir -p /out; \
    printf '%s\n' "${VERSION}" > /out/LINK_VERSION; \
    for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X github.com/synus/link/internal/config.Version=${VERSION}" \
        -o "/out/synus-link-linux-${arch}" ./cmd/synus-link; \
    done; \
    cat /out/LINK_VERSION; ls -l /out

# ---------------------------------------------------------------------------
# Stage 5 — assemble /app/releases: bundle, link binaries, installer, manifest.
# The manifest is written by scripts/release/write_manifest.sh, which build_local.sh also uses.
# That script takes one version; the link's own version is then set with jq.
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim AS release
RUN apt-get update \
    && apt-get install -y --no-install-recommends jq \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app/releases

COPY --from=bundle /out/release/ ./
COPY --from=link /out/synus-link-linux-amd64 /out/synus-link-linux-arm64 ./
COPY deploy/node/install.sh deploy/node/uninstall.sh ./
COPY --from=bundle /out/VERSION /tmp/VERSION
COPY --from=link /out/LINK_VERSION /tmp/LINK_VERSION
COPY scripts/release/write_manifest.sh /tmp/write_manifest.sh
RUN set -eu; \
    sh /tmp/write_manifest.sh /app/releases "$(tr -d '[:space:]' < /tmp/VERSION)"; \
    LINK_VERSION="$(tr -d '[:space:]' < /tmp/LINK_VERSION)"; \
    jq --arg v "${LINK_VERSION}" '.link.version = $v' manifest.json > /tmp/manifest.json; \
    mv /tmp/manifest.json manifest.json; \
    jq -e --arg v "${LINK_VERSION}" '.link.version == $v' manifest.json >/dev/null; \
    rm -f /tmp/VERSION /tmp/LINK_VERSION /tmp/write_manifest.sh; \
    cat /app/releases/manifest.json; ls -l /app/releases

# ---------------------------------------------------------------------------
# Stage 5b — the skill library for the hub's built-in cloud agent (text it reads;
# nothing in it is executed). Caches and files over 5 MB are dropped.
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim AS skills
COPY agent/overlay/skills/ /skills/
RUN set -eux; \
    find /skills -type d \( -name __pycache__ -o -name node_modules -o -name .git \) -prune -exec rm -rf {} +; \
    find /skills -type f -size +5M -delete; \
    find /skills -type l -delete; \
    find /skills -name SKILL.md | wc -l

# ---------------------------------------------------------------------------
# Stage 6 — slim runtime. Just the binary + CA certs + the node release. Runs as
# a non-root user (uid 10001, see below); /data is the only writable state.
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

# Runtime users (fixed ids: the hub binary relies on them, see docs/specs/KEYD.md).
#   synus      10001  the web-facing hub process; owns the data volume
#   synus-keyd 10002  synus-keyd, the key-custody sidecar (master key, refresh tokens)
RUN groupadd --gid 10001 synus && groupadd --gid 10002 synus-keyd \
    && useradd --uid 10001 --gid 10001 --create-home --shell /usr/sbin/nologin synus \
    && useradd --uid 10002 --gid 10002 --no-create-home --shell /usr/sbin/nologin synus-keyd \
    && mkdir -p /data/bundles && chown -R synus:synus /data

COPY --from=build /out/synus-hub /usr/local/bin/synus-hub
# Node bootstrap script served at /install.sh (the hub reads this path by default).
COPY deploy/node/install.sh deploy/node/uninstall.sh /app/deploy/node/
# Node release built in this image (stage "release"): the agent bundle, synus-link
# binaries, install.sh and manifest.json. The hub serves it whenever /data/bundles has
# no release of its own, so server connections work right after deploy.
# Files in the bundles volume win.
COPY --from=release /app/releases/ /app/releases/
# Skill library for the cloud agent (stage "skills"), read at startup from SYNUS_SKILLS_DIR.
COPY --from=skills /skills/ /app/skills/

# No USER line on purpose: the hub starts as root only long enough to give
# synus-keyd its own uid (Postgres deploys) and then drops itself to uid 10001
# before opening the database or any listener (cmd/synus-hub/keyd_linux.go).
# It never serves as root; if the drop fails it exits. Started with an explicit
# non-root user (docker run --user 10001, compose user:) it skips the split and
# runs keyd as the same uid: the admin panel then shows "isolation: same_uid".
# SQLite deploys also report same_uid (the database file belongs to uid 10001).
WORKDIR /data

# Defaults for a Coolify/Traefik deploy (the hub sits behind one reverse proxy),
# so none of these need to be set in Coolify. If the container port is exposed
# directly to the internet, set SYNUS_TRUST_PROXY= (empty).
ENV SYNUS_ADDR=:8642 \
    SYNUS_DATA_DIR=/data \
    SYNUS_BUNDLE_DIR=/data/bundles \
    SYNUS_BUILTIN_BUNDLE_DIR=/app/releases \
    SYNUS_SKILLS_DIR=/app/skills \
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
