#!/usr/bin/env bash
# Synus node bootstrap. Served by the hub as /install.sh.
#
#   curl -fsSL --proto '=https' https://HUB/install.sh | SYNUS_JOIN_TOKEN=<token> sudo --preserve-env=SYNUS_JOIN_TOKEN bash -s -- --hub https://HUB [options]
#   SYNUS_JOIN_TOKEN=<token> sudo --preserve-env=SYNUS_JOIN_TOKEN bash install.sh --hub https://HUB [options]
#
# Supported: Ubuntu 22.04+ / Debian 12+ (OpenSSL 3 is required for Ed25519 release checks),
# amd64 or arm64, systemd, run as root. Idempotent: re-running upgrades packages, units and
# the link binary and keeps an existing registration.
#
# Accounts and trust boundaries
#   synus        runs the agent (synus-agent.service). Owns /home/synus (agent home /home/synus/.synus).
#   synus-link   runs the link daemon (synus-link.service). Owns /var/lib/synus-link (0700): the node's
#                X25519 private key, node token, replay state and installed release seq. The agent
#                unit cannot see this directory (InaccessiblePaths=), and the agent account cannot read it.
#   synus-spool  group of both; /var/spool/synus is the only hand-off. synus-link never writes the agent
#                home itself: it queues jobs that synus-apply.service performs as `synus`.
#   No sudo for either account (unless --allow-apt, see below). The link restarts/stops the agent through
#   trigger files watched by root-owned systemd .path units that each run one fixed systemctl command.
#
# Supply chain
#   Every synus-link binary and agent bundle must carry a release manifest signed by the offline Synus
#   release key (X-Synus-Manifest / X-Synus-Signature). The key is pinned in this script
#   (RELEASE_PUBKEY_B64, stamped at release time with `synus-release stamp-installer`), written to
#   /etc/synus/release.pub and compiled into synus-link. Seq numbers must increase (no downgrades).
#   uv is pinned by version and sha256. The agent itself needs CPython 3.14 (every core dependency
#   is gated python_version >= '3.14' and uv.lock only resolves there): `synus-link install-bundle`
#   fetches it with uv (checksums verified by uv) as `synus`, then runs
#   `uv sync --locked --no-dev --python 3.14 --extra messaging` into a per-version venv
#   (versions/<v>/.venv), after the bundle's own scripts/synus/preflight.sh --json passed.
#   See scripts/synus/REQUIREMENTS.md in the agent bundle.
#
# Options
#   --hub URL           hub base URL, https only (or env SYNUS_HUB_URL)
#   --version V         agent bundle version (default: latest)
#   --with-docker       also install Docker (adds `synus` to the docker group = root-equivalent; this
#                       also defeats the agent/link separation, since containers can mount any path)
#   --allow-apt         let the agent install apt packages through the root-owned wrapper
#                       /usr/local/sbin/synus-apt-install (names only; package scripts still run as root)
#   --release-pubkey K  override the pinned release key (base64 Ed25519); for self-hosted releases
#   --insecure-dev      allow http://localhost hub (testing only)
#   --join-token T      DEPRECATED: visible in the process list; use the SYNUS_JOIN_TOKEN env var
#   A bare first argument is still accepted as the join token (deprecated, same reason).
set -euo pipefail

# The hub substitutes this placeholder when serving the script.
HUB_URL_DEFAULT="__SYNUS_HUB_URL__"
# Stamped at release time (synus-release stamp-installer). The hub must NOT substitute it.
RELEASE_PUBKEY_B64="cpEJ0oHghhEFczIqxJ6yXqL3sh0aiSy2HPzrNiCKRHM="

# Pinned third-party installer (verify before bumping: sha256 from the official release's
# uv-<target>.tar.gz.sha256 files). The agent requires uv >= 0.11.
UV_VERSION="0.13.7"
UV_SHA256_amd64="c5221ff41b7892bfc223543883600125f6a47fe845093e0f5bdff4f359196d83"
UV_SHA256_arm64="71279f8d3c67241e807b9d8db872d1bf541579fb9f08b7d1eb1682196d1e57dc"

SYNUS_USER="synus"
LINK_USER="synus-link"
SPOOL_GROUP="synus-spool"
SYNUS_HOME_DIR="/home/${SYNUS_USER}"
SYNUS_HOME="${SYNUS_HOME_DIR}/.synus"
SYNUS_WORKDIR="${SYNUS_HOME_DIR}/synus"
LINK_STATE="/var/lib/synus-link"
SPOOL="/var/spool/synus"
ETC_DIR="/etc/synus"
AGENT_PORT="8650"
SAFE_PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

JOIN_TOKEN="${SYNUS_JOIN_TOKEN:-}"
HUB_URL="${SYNUS_HUB_URL:-}"
VERSION="latest"
WITH_DOCKER=0
ALLOW_APT=0
INSECURE_DEV=0
TMP=""

log()   { printf '[synus-install] %s\n' "$*"; }
warn()  { printf '[synus-install] WARNING: %s\n' "$*" >&2; }
phase() { printf '[synus-install] SYNUS_PHASE %s\n' "$1"; }
die()   { printf '[synus-install] ERROR: %s\n' "$*" >&2; exit 1; }

# ---- helpers -------------------------------------------------------------------------------------

# Run as the agent / link user with a clean, explicit environment.
as_synus() {
  runuser -u "$SYNUS_USER" -- env -i "HOME=${SYNUS_HOME_DIR}" "SYNUS_HOME=${SYNUS_HOME}" "HERMES_HOME=${SYNUS_HOME}" \
    "SYNUS_WORKDIR=${SYNUS_WORKDIR}" "LANG=C.UTF-8" "PATH=/usr/local/bin:/usr/bin:/bin:${SYNUS_HOME_DIR}/.local/bin" "$@"
}
as_link() {
  runuser -u "$LINK_USER" -- env -i "HOME=${LINK_STATE}" "SYNUS_HOME=${SYNUS_HOME}" "SYNUS_LINK_STATE=${LINK_STATE}" \
    "SYNUS_SPOOL=${SPOOL}" "LANG=C.UTF-8" "PATH=/usr/local/bin:/usr/bin:/bin" "$@"
}

# Refuse to operate on a path that is a symlink (an unprivileged owner could point it anywhere).
no_symlink() { local p; for p in "$@"; do [ -L "$p" ] && die "refusing to use $p: it is a symlink"; done; return 0; }

# curl for third-party downloads: https only, also on redirects.
curl_https() {
  curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --tlsv1.2 \
    --retry 3 --retry-delay 2 --connect-timeout 20 "$@"
}

# hub_fetch <url> <outfile> [bearer-token] -> response headers in $TMP/headers.
# The token is passed through a curl config on stdin, never on the command line (ps).
hub_fetch() {
  local url="$1" out="$2" token="${3:-}" proto="=https"
  [ "$INSECURE_DEV" -eq 1 ] && proto="=https,http"
  local args=(--fail --silent --show-error --location --proto "$proto" --proto-redir "$proto" --tlsv1.2
    --retry 3 --retry-delay 2 --connect-timeout 20 --max-filesize 1073741824 -D "$TMP/headers" -o "$out")
  if [ -n "$token" ]; then
    printf 'header = "Authorization: Bearer %s"\n' "$token" | curl "${args[@]}" -K - "$url"
  else
    curl "${args[@]}" "$url"
  fi
}
header() { # header <name> -> value of the last matching response header
  tr -d '\r' < "$TMP/headers" | awk -F': *' -v h="$(printf '%s' "$1" | tr 'A-Z' 'a-z')" 'tolower($1)==h {v=$2} END {print v}'
}
verify_sha() { # verify_sha <file> <expected>
  local want got
  want="$(printf '%s' "$2" | tr 'A-F' 'a-f')"
  [[ "$want" =~ ^[0-9a-f]{64}$ ]] || die "no valid sha256 for $(basename "$1")"
  got="$(sha256sum "$1" | awk '{print $1}')"
  [ "$got" = "$want" ] || die "sha256 mismatch for $(basename "$1") (expected $want, got $got)"
}

# release_pem <out>: SPKI PEM for the pinned raw Ed25519 key (DER prefix 302a300506032b6570032100).
release_pem() {
  { printf '\060\052\060\005\006\003\053\145\160\003\041\000'; printf '%s' "$RELEASE_PUBKEY_B64" | base64 -d; } > "$TMP/release.der"
  [ "$(wc -c < "$TMP/release.der")" -eq 44 ] || die "pinned release key is not a 32-byte Ed25519 key"
  openssl pkey -pubin -inform DER -in "$TMP/release.der" -out "$1" 2>/dev/null || die "cannot parse the pinned release key"
}

# fingerprint_b64 <base64 key>: SHA-256 of the raw key, first 20 bytes, base32, groups of 4.
fingerprint_b64() {
  printf '%s' "$1" | base64 -d | openssl dgst -sha256 -binary | head -c 20 | base32 | tr -d '=\n' | sed 's/.\{4\}/&-/g; s/-$//'
}

# verify_release <artifact> <expected manifest file name> <last seq> <active version>
# Checks X-Synus-Manifest / X-Synus-Signature (from $TMP/headers) against the pinned key, the canonical
# form, the file name, the sha256 and the seq. Prints "version seq sha256".
verify_release() {
  local file="$1" name="$2" last_seq="$3" active="$4" m_b64 s_b64 m_ver m_seq m_sha m_file
  m_b64="$(header x-synus-manifest)"
  s_b64="$(header x-synus-signature)"
  [ -n "$m_b64" ] && [ -n "$s_b64" ] || die "the hub served ${name} without a release signature; refusing to install it"
  printf '%s' "$m_b64" | base64 -d > "$TMP/manifest.json" 2>/dev/null || die "release manifest for ${name} is not base64"
  printf '%s' "$s_b64" | base64 -d > "$TMP/manifest.sig" 2>/dev/null || die "release signature for ${name} is not base64"
  openssl pkeyutl -verify -pubin -inkey "$TMP/release.pem" -rawin -in "$TMP/manifest.json" -sigfile "$TMP/manifest.sig" >/dev/null 2>&1 ||
    die "release signature check FAILED for ${name}; refusing to install it"
  # The signed bytes must be the canonical encoding (sorted keys, compact): no duplicate-key tricks.
  [ "$(jq -cjS . "$TMP/manifest.json")" = "$(cat "$TMP/manifest.json")" ] || die "release manifest for ${name} is not canonical"
  m_file="$(jq -r '.file' "$TMP/manifest.json")"
  m_ver="$(jq -r '.version' "$TMP/manifest.json")"
  m_seq="$(jq -r '.seq' "$TMP/manifest.json")"
  m_sha="$(jq -r '.sha256' "$TMP/manifest.json")"
  [ "$m_file" = "$name" ] || die "release manifest is for '${m_file}', expected '${name}'"
  [[ "$m_seq" =~ ^[1-9][0-9]{0,18}$ ]] || die "release manifest for ${name} has no valid seq"
  [[ "$m_ver" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$ ]] && [[ "$m_ver" != *..* ]] || die "release manifest has an invalid version"
  verify_sha "$file" "$m_sha"
  if [ "$m_seq" -le "$last_seq" ] && ! { [ "$m_seq" -eq "$last_seq" ] && [ "$m_ver" = "$active" ]; }; then
    die "downgrade refused for ${name}: release seq ${m_seq} is not newer than installed seq ${last_seq}"
  fi
  printf '%s %s %s\n' "$m_ver" "$m_seq" "$m_sha"
}

# ---- steps ---------------------------------------------------------------------------------------

parse_args() {
  local positional=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --join-token)     [ $# -ge 2 ] || die "--join-token needs a value"
                        warn "--join-token is visible in the process list; use SYNUS_JOIN_TOKEN=... instead"
                        JOIN_TOKEN="$2"; shift 2 ;;
      --hub)            [ $# -ge 2 ] || die "--hub needs a value"; HUB_URL="$2"; shift 2 ;;
      --version)        [ $# -ge 2 ] || die "--version needs a value"; VERSION="$2"; shift 2 ;;
      --with-docker)    WITH_DOCKER=1; shift ;;
      --allow-apt)      ALLOW_APT=1; shift ;;
      --no-sudo-apt)    shift ;;  # old flag; apt access is now opt-in (--allow-apt)
      --release-pubkey) [ $# -ge 2 ] || die "--release-pubkey needs a value"; RELEASE_PUBKEY_B64="$2"; shift 2 ;;
      --insecure-dev)   INSECURE_DEV=1; shift ;;
      -h|--help)        sed -n '2,40p' "$0" 2>/dev/null || true; exit 0 ;;
      --*)              die "unknown option: $1" ;;
      *)                positional+=("$1"); shift ;;
    esac
  done
  if [ "${#positional[@]}" -ge 1 ]; then
    warn "passing the join token as an argument is deprecated (visible in ps); use SYNUS_JOIN_TOKEN=..."
    [ -n "$JOIN_TOKEN" ] || JOIN_TOKEN="${positional[0]}"
  fi
  if [ "${#positional[@]}" -ge 2 ] && [ -z "$HUB_URL" ]; then HUB_URL="${positional[1]}"; fi
  if [ -z "$HUB_URL" ] && [ "$HUB_URL_DEFAULT" != "__SYNUS_HUB_URL__" ]; then HUB_URL="$HUB_URL_DEFAULT"; fi
  HUB_URL="${HUB_URL%/}"
  unset SYNUS_JOIN_TOKEN
}

preflight() {
  [ "$(id -u)" -eq 0 ] || die "run as root (use sudo)"
  export PATH="$SAFE_PATH"
  umask 022
  [ -n "$HUB_URL" ] || die "hub URL missing (pass --hub https://...)"
  case "$HUB_URL" in
    https://*) ;;
    http://localhost:*|http://localhost|http://127.0.0.1:*|http://127.0.0.1)
      [ "$INSECURE_DEV" -eq 1 ] || die "plain http is only allowed with --insecure-dev for localhost" ;;
    *) die "hub URL must start with https://" ;;
  esac
  case "$VERSION" in
    latest) ;;
    *[!A-Za-z0-9._+-]*|""|*..*) die "invalid --version" ;;
  esac
  case "$RELEASE_PUBKEY_B64" in
    cpEJ0oHghhEFczIqxJ6yXqL3sh0aiSy2HPzrNiCKRHM=|"") die "no release public key is pinned in this installer (stamp it with synus-release, or pass --release-pubkey)" ;;
  esac
  if [ -z "$JOIN_TOKEN" ] && [ ! -s "${LINK_STATE}/state.json" ] && [ ! -s "${SYNUS_HOME}/link/state.json" ]; then
    die "join token missing (run with SYNUS_JOIN_TOKEN=<token>)"
  fi
  [ -r /etc/os-release ] || die "cannot read /etc/os-release"
  # shellcheck disable=SC1091
  . /etc/os-release
  case "${ID:-} ${ID_LIKE:-}" in
    *debian*|*ubuntu*) ;;
    *) die "unsupported OS '${PRETTY_NAME:-unknown}': Ubuntu/Debian only" ;;
  esac
  command -v apt-get >/dev/null || die "apt-get not found"
  command -v systemctl >/dev/null || die "systemd is required"
  command -v runuser >/dev/null || die "runuser (util-linux) is required"
  case "$(uname -m)" in
    x86_64|amd64)  ARCH="amd64"; UV_TARGET="x86_64-unknown-linux-gnu" ;;
    aarch64|arm64) ARCH="arm64"; UV_TARGET="aarch64-unknown-linux-gnu" ;;
    *) die "unsupported CPU architecture $(uname -m)" ;;
  esac
  TMP="$(mktemp -d /tmp/synus-install.XXXXXX)"
  chmod 700 "$TMP"
  trap 'rm -rf "$TMP"' EXIT
}

setup_accounts() {
  phase connecting
  log "creating accounts ${SYNUS_USER}, ${LINK_USER} and group ${SPOOL_GROUP}"
  getent group "$SPOOL_GROUP" >/dev/null || groupadd --system "$SPOOL_GROUP"
  if ! id -u "$SYNUS_USER" >/dev/null 2>&1; then
    useradd --system --create-home --home-dir "$SYNUS_HOME_DIR" --shell /bin/bash --user-group "$SYNUS_USER"
  fi
  if ! id -u "$LINK_USER" >/dev/null 2>&1; then
    useradd --system --no-create-home --home-dir "$LINK_STATE" --shell /usr/sbin/nologin --user-group "$LINK_USER"
  fi
  passwd -l "$SYNUS_USER" >/dev/null 2>&1 || true   # no password login, ever
  passwd -l "$LINK_USER" >/dev/null 2>&1 || true
  usermod -a -G "$SPOOL_GROUP" "$SYNUS_USER"
  usermod -a -G "$SPOOL_GROUP" "$LINK_USER"
  # The link account must not be able to read the agent's files and vice versa.
  if id -nG "$LINK_USER" | tr ' ' '\n' | grep -qx "$SYNUS_USER"; then gpasswd -d "$LINK_USER" "$SYNUS_USER" >/dev/null; fi

  # Agent home: created and modified only as the agent user.
  no_symlink "$SYNUS_HOME_DIR"
  [ -d "$SYNUS_HOME_DIR" ] || die "$SYNUS_HOME_DIR is missing"
  [ "$(stat -c %U "$SYNUS_HOME_DIR")" = "$SYNUS_USER" ] || die "$SYNUS_HOME_DIR is not owned by ${SYNUS_USER}"
  as_synus mkdir -p "$SYNUS_HOME" "$SYNUS_WORKDIR/projects" "$SYNUS_WORKDIR/logs" "$SYNUS_WORKDIR/bin"
  as_synus chmod 700 "$SYNUS_HOME"

  # Link state: root creates the top dir (parent is root-owned), the link user the rest.
  no_symlink "$LINK_STATE" "$SPOOL"
  install -d -m 0700 -o "$LINK_USER" -g "$LINK_USER" "$LINK_STATE"
  as_link mkdir -p "$LINK_STATE/ctl" "$LINK_STATE/tmp"
  as_link chmod 700 "$LINK_STATE/ctl" "$LINK_STATE/tmp"
  install -d -m 2770 -o "$LINK_USER" -g "$SPOOL_GROUP" "$SPOOL"
  local d
  for d in jobs results blobs tmp; do
    as_link mkdir -p "$SPOOL/$d"
    as_link chmod 2770 "$SPOOL/$d"
  done
  install -d -m 0755 -o root -g root "$ETC_DIR"

  migrate_old_link_state
}

# Older installs kept the link key and token in the agent home, readable by the agent.
migrate_old_link_state() {
  if as_synus test -f "$SYNUS_HOME/link/state.json" && ! as_link test -s "$LINK_STATE/state.json"; then
    warn "moving link state out of the agent home; the old node key was readable by the agent account."
    warn "consider removing this server in the Synus app and re-adding it to rotate the node key."
    local f
    for f in key state.json; do
      if as_synus test -f "$SYNUS_HOME/link/$f"; then
        as_synus cat "$SYNUS_HOME/link/$f" | as_link sh -c 'umask 077; cat > "$1"' _ "$LINK_STATE/$f"
      fi
    done
  fi
  if as_link test -s "$LINK_STATE/state.json"; then
    as_synus rm -rf "$SYNUS_HOME/link"
  fi
}

install_deps() {
  phase installing_deps
  export DEBIAN_FRONTEND=noninteractive
  log "installing system packages"
  apt-get update -y
  # Agent requirements (scripts/synus/REQUIREMENTS.md): no distro python3 and no compiler (uv fetches a
  # standalone CPython 3.14 and uv.lock resolves to prebuilt wheels). jq + openssl are for this installer.
  # Node.js and ffmpeg are not needed for the API-server agent (browser/voice features fetch their own or are optional).
  local pkgs=(ca-certificates curl tar gzip xz-utils bash git procps libstdc++6 ripgrep jq openssl)
  [ "$ALLOW_APT" -eq 1 ] && pkgs+=(sudo)
  apt-get install -y --no-install-recommends "${pkgs[@]}"
  openssl version | grep -Eq '^OpenSSL [3-9]\.' || die "OpenSSL 3 or newer is required (Ed25519 release signatures)"

  if ! command -v uv >/dev/null 2>&1 || ! uv --version 2>/dev/null | grep -q "^uv ${UV_VERSION}\b"; then
    log "installing uv ${UV_VERSION} (pinned)"
    local uv_sha_var="UV_SHA256_${ARCH}"
    curl_https -o "$TMP/uv.tar.gz" "https://github.com/astral-sh/uv/releases/download/${UV_VERSION}/uv-${UV_TARGET}.tar.gz"
    verify_sha "$TMP/uv.tar.gz" "${!uv_sha_var}"
    mkdir -p "$TMP/uv"
    tar -xzf "$TMP/uv.tar.gz" -C "$TMP/uv" --no-same-owner
    install -m 0755 -o root -g root "$TMP/uv/uv-${UV_TARGET}/uv" /usr/local/bin/uv
    install -m 0755 -o root -g root "$TMP/uv/uv-${UV_TARGET}/uvx" /usr/local/bin/uvx
  fi
  command -v uv >/dev/null || die "uv installation failed"
  # uv must be >= 0.11 (the pinned release is). The interpreter (CPython 3.14) is installed per
  # bundle by `synus-link install-bundle` as the agent user, right after the bundle's preflight.
  uv --version | grep -Eq '^uv (0\.1[1-9]|0\.[2-9][0-9]|[1-9])' || die "uv is older than 0.11"

  if [ "$WITH_DOCKER" -eq 1 ]; then
    log "installing Docker"
    apt-get install -y docker.io
    usermod -aG docker "$SYNUS_USER"
    systemctl enable --now docker
  fi
}

install_link_binary() {
  release_pem "$TMP/release.pem"
  log "release key fingerprint: $(fingerprint_b64 "$RELEASE_PUBKEY_B64")"
  log "downloading synus-link (${ARCH})"
  hub_fetch "${HUB_URL}/api/node/link-binary?os=linux&arch=${ARCH}" "$TMP/synus-link"
  local last_seq=0 last_ver="" ver seq sha
  if [ -s "$ETC_DIR/link-release" ]; then read -r last_seq last_ver < "$ETC_DIR/link-release" || true; fi
  [[ "$last_seq" =~ ^[0-9]+$ ]] || last_seq=0
  read -r ver seq sha < <(verify_release "$TMP/synus-link" "synus-link-linux-${ARCH}" "$last_seq" "$last_ver")
  [ -n "$sha" ] || die "release verification failed for synus-link"
  install -m 0755 -o root -g root "$TMP/synus-link" /usr/local/bin/synus-link.new
  mv -f /usr/local/bin/synus-link.new /usr/local/bin/synus-link
  ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-secrets
  ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-delegate
  # A binary with a compiled-in key must agree with the key this script pins.
  local bin_key
  bin_key="$(/usr/local/bin/synus-link release-pubkey)"
  if [ -n "$bin_key" ] && [ "$bin_key" != "$RELEASE_PUBKEY_B64" ]; then
    die "synus-link pins a different release key than this installer"
  fi
  printf '%s\n' "$RELEASE_PUBKEY_B64" > "$TMP/release.pub"
  install -m 0644 -o root -g root "$TMP/release.pub" "$ETC_DIR/release.pub"
  printf '%s %s\n' "$seq" "$ver" > "$TMP/link-release"
  install -m 0644 -o root -g root "$TMP/link-release" "$ETC_DIR/link-release"
  log "synus-link: $(/usr/local/bin/synus-link version) (release seq ${seq})"
}

register_node() {
  if as_link test -s "$LINK_STATE/state.json"; then
    log "node already registered, keeping existing registration"
  else
    [ -n "$JOIN_TOKEN" ] || die "join token missing (run with SYNUS_JOIN_TOKEN=<token>)"
    log "registering node with ${HUB_URL}"
    local insecure=()
    [ "$INSECURE_DEV" -eq 1 ] && insecure=(--insecure-dev)
    # The token reaches synus-link through stdin -> environment, never through any argv (ps).
    printf '%s' "$JOIN_TOKEN" | as_link sh -c 'SYNUS_JOIN_TOKEN="$(cat)"; export SYNUS_JOIN_TOKEN; exec "$@"' _ \
      /usr/local/bin/synus-link register --hub "$HUB_URL" "${insecure[@]}"
  fi
  JOIN_TOKEN=""
  NODE_TOKEN="$(as_link jq -r '.node_token // empty' "$LINK_STATE/state.json")"
  [ -n "$NODE_TOKEN" ] || die "registration did not produce a node token"
}

install_agent() {
  phase installing_agent
  log "downloading agent bundle (${VERSION})"
  hub_fetch "${HUB_URL}/api/node/bundle?version=${VERSION}" "$TMP/bundle.tar.gz" "$NODE_TOKEN"
  local bv
  bv="$(header x-synus-version)"
  [ "$VERSION" = latest ] || bv="${bv:-$VERSION}"
  [[ "$bv" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$ ]] && [[ "$bv" != *..* ]] && [ "$bv" != latest ] ||
    die "hub did not report a concrete bundle version (X-Synus-Version)"
  [ "$VERSION" = latest ] || [ "$bv" = "$VERSION" ] || die "hub served version ${bv}, requested ${VERSION}"

  local last_seq last_ver ver seq sha
  last_seq="$(as_link sh -c 'jq -r ".agent_seq // 0" "$1" 2>/dev/null || echo 0' _ "$LINK_STATE/release.json")"
  last_ver="$(as_link sh -c 'jq -r ".agent_version // empty" "$1" 2>/dev/null || true' _ "$LINK_STATE/release.json")"
  [[ "$last_seq" =~ ^[0-9]+$ ]] || last_seq=0
  read -r ver seq sha < <(verify_release "$TMP/bundle.tar.gz" "synus-agent-${bv}.tar.gz" "$last_seq" "$last_ver")
  [ -n "$sha" ] && [ "$ver" = "$bv" ] || die "release verification failed for the agent bundle"
  AGENT_VERSION="$ver"

  # API key: generated once, kept across re-runs (read as the agent user, never by root).
  API_KEY="$(as_synus sh -c 'grep "^API_SERVER_KEY=" "$SYNUS_HOME/.env" 2>/dev/null | tail -n1 | cut -d= -f2-' || true)"
  [ -n "$API_KEY" ] || API_KEY="$(openssl rand -hex 32)"
  [[ "$API_KEY" =~ ^[A-Za-z0-9._~+/=-]{16,256}$ ]] || die "unexpected API_SERVER_KEY format in ${SYNUS_HOME}/.env"

  if [ "$last_ver" = "$ver" ] && as_synus test -x "${SYNUS_HOME}/versions/${ver}/.venv/bin/synus"; then
    log "agent ${ver} already installed"
  else
    log "installing agent ${ver} (release seq ${seq}): preflight, CPython 3.14, uv sync --locked (this can take several minutes)"
    local stage
    stage="$(as_synus mktemp -d "${SYNUS_HOME}/.install.XXXXXX")"
    as_synus sh -c 'cat > "$1"' _ "${stage}/bundle.tar.gz" < "$TMP/bundle.tar.gz"
    # Extraction (no links, no traversal, size caps), uv and the overlay installer all run as `synus`.
    # The API key travels on stdin, not argv.
    if ! printf '%s' "$API_KEY" | as_synus sh -c 'SYNUS_API_SERVER_KEY="$(cat)"; export SYNUS_API_SERVER_KEY; exec "$@" </dev/null' _ \
        env "SYNUS_API_SERVER_PORT=${AGENT_PORT}" \
        /usr/local/bin/synus-link install-bundle --file "${stage}/bundle.tar.gz" --version "$ver" --sha256 "$sha"; then
      as_synus rm -rf "$stage"
      die "agent installation failed (host preflight, CPython 3.14 or uv sync --locked; details above, see scripts/synus/REQUIREMENTS.md in the bundle)"
    fi
    as_synus rm -rf "$stage"
  fi
  # The agent must only ever listen on loopback, whatever the overlay installer did.
  as_synus grep -qx 'API_SERVER_HOST=127.0.0.1' "${SYNUS_HOME}/.env" ||
    die "refusing to continue: API_SERVER_HOST is not 127.0.0.1 in ${SYNUS_HOME}/.env"
  as_synus chmod 600 "${SYNUS_HOME}/.env"
  # Hand the link its copy of the API key and the installed release (it cannot read the agent home).
  printf '%s\n' "$API_KEY" | as_link /usr/local/bin/synus-link set-local --agent-version "$ver" --agent-seq "$seq" --agent-key-stdin
  API_KEY=""
}

install_privileges() {
  phase starting
  if [ "$ALLOW_APT" -eq 1 ]; then
    log "allowing the agent to install apt packages via /usr/local/sbin/synus-apt-install"
    cat > "$TMP/synus-apt-install" <<'WRAP'
#!/bin/bash
# synus-apt-install PACKAGE... : the only root command the `synus` account may run (via sudo).
# Package names only; options, paths, versions and .deb files are refused.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin DEBIAN_FRONTEND=noninteractive LC_ALL=C
if [ "$#" -lt 1 ] || [ "$#" -gt 32 ]; then echo "usage: synus-apt-install <package>..." >&2; exit 2; fi
for p in "$@"; do
  if ! [[ "$p" =~ ^[a-z0-9][a-z0-9+.-]+$ ]]; then echo "synus-apt-install: invalid package name: $p" >&2; exit 2; fi
done
exec apt-get install -y --no-install-recommends -- "$@"
WRAP
    install -m 0755 -o root -g root "$TMP/synus-apt-install" /usr/local/sbin/synus-apt-install
    {
      echo "# Managed by the Synus installer (--allow-apt). Package installs only, through a validating wrapper."
      echo "Defaults!/usr/local/sbin/synus-apt-install env_reset, !requiretty"
      echo "${SYNUS_USER} ALL=(root) NOPASSWD: /usr/local/sbin/synus-apt-install"
    } > "$TMP/sudoers"
    visudo -cf "$TMP/sudoers" >/dev/null || die "generated sudoers file is invalid"
    install -m 0440 -o root -g root "$TMP/sudoers" /etc/sudoers.d/synus
  else
    # No sudo at all for the Synus accounts (also removes grants from older installs).
    rm -f /etc/sudoers.d/synus /usr/local/sbin/synus-apt-install
  fi
}

install_units() {
  local systemctl agent_hardening
  systemctl="$(command -v systemctl)"
  if [ "$ALLOW_APT" -eq 1 ]; then
    # sudo needs setuid and apt writes /usr: both are impossible under NoNewPrivileges/ProtectSystem.
    agent_hardening="NoNewPrivileges=false"
  else
    agent_hardening="NoNewPrivileges=true
ProtectSystem=full"
  fi

  cat > /etc/systemd/system/synus-agent.service <<EOF
[Unit]
Description=Synus agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SYNUS_USER}
Group=${SYNUS_USER}
WorkingDirectory=${SYNUS_WORKDIR}
Environment=HOME=${SYNUS_HOME_DIR}
Environment=SYNUS_HOME=${SYNUS_HOME}
Environment=HERMES_HOME=${SYNUS_HOME}
Environment=PATH=${SYNUS_HOME}/current/.venv/bin:/usr/local/bin:/usr/bin:/bin:${SYNUS_HOME_DIR}/.local/bin
# The agent loads \$HERMES_HOME/.env itself (as ${SYNUS_USER}); no EnvironmentFile= so PID 1 never reads it.
ExecStart=${SYNUS_HOME}/current/.venv/bin/synus gateway run
Restart=on-failure
RestartSec=3
UMask=0077
PrivateTmp=true
${agent_hardening}
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
InaccessiblePaths=-${LINK_STATE} -${SPOOL}

[Install]
WantedBy=multi-user.target
EOF

  cat > /etc/systemd/system/synus-link.service <<EOF
[Unit]
Description=Synus link (connects this server to Synus)
After=network-online.target synus-agent.service
Wants=network-online.target
# Uninstall removes state.json; the daemon then stays down (also after reboot).
ConditionPathExists=${LINK_STATE}/state.json

[Service]
Type=simple
User=${LINK_USER}
Group=${LINK_USER}
SupplementaryGroups=${SPOOL_GROUP}
WorkingDirectory=${LINK_STATE}
Environment=HOME=${LINK_STATE}
Environment=SYNUS_HOME=${SYNUS_HOME}
Environment=SYNUS_LINK_STATE=${LINK_STATE}
Environment=SYNUS_SPOOL=${SPOOL}
Environment=SYNUS_AGENT_URL=http://127.0.0.1:${AGENT_PORT}
Environment=SYNUS_AGENT_USER=${SYNUS_USER}
Environment=SYNUS_SOCK_GROUP=${SPOOL_GROUP}
RuntimeDirectory=synus-link
RuntimeDirectoryMode=0750
Environment=PATH=/usr/local/bin:/usr/bin:/bin
ExecStart=/usr/local/bin/synus-link run
Restart=on-failure
RestartSec=2
UMask=0077
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=${LINK_STATE} ${SPOOL}
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
ProtectHostname=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged
SystemCallErrorNumber=EPERM
CapabilityBoundingSet=
AmbientCapabilities=

[Install]
WantedBy=multi-user.target
EOF

  # Spool consumer: runs link jobs inside the agent home as the agent user.
  cat > /etc/systemd/system/synus-apply.path <<EOF
[Unit]
Description=Synus link job queue

[Path]
DirectoryNotEmpty=${SPOOL}/jobs
Unit=synus-apply.service

[Install]
WantedBy=multi-user.target
EOF
  cat > /etc/systemd/system/synus-apply.service <<EOF
[Unit]
Description=Apply queued Synus link jobs as ${SYNUS_USER}

[Service]
Type=oneshot
User=${SYNUS_USER}
Group=${SYNUS_USER}
SupplementaryGroups=${SPOOL_GROUP}
WorkingDirectory=${SYNUS_HOME_DIR}
Environment=HOME=${SYNUS_HOME_DIR}
Environment=SYNUS_HOME=${SYNUS_HOME}
Environment=HERMES_HOME=${SYNUS_HOME}
Environment=SYNUS_WORKDIR=${SYNUS_WORKDIR}
Environment=PATH=/usr/local/bin:/usr/bin:/bin:${SYNUS_HOME_DIR}/.local/bin
ExecStart=/usr/local/bin/synus-link apply --spool ${SPOOL}
TimeoutStartSec=50min
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
InaccessiblePaths=-${LINK_STATE}
EOF

  # Agent restart/stop requested by the link through trigger files; each unit runs one fixed command.
  local action verb
  for action in restart stop; do
    verb="$action"
    cat > "/etc/systemd/system/synus-agent-${action}.path" <<EOF
[Unit]
Description=Synus link request: ${verb} synus-agent

[Path]
PathModified=${LINK_STATE}/ctl/${action}-agent
Unit=synus-agent-${action}.service

[Install]
WantedBy=multi-user.target
EOF
    cat > "/etc/systemd/system/synus-agent-${action}.service" <<EOF
[Unit]
Description=${verb} synus-agent (requested by synus-link)

[Service]
Type=oneshot
ExecStart=${systemctl} ${verb} synus-agent.service
EOF
  done
  chmod 644 /etc/systemd/system/synus-agent.service /etc/systemd/system/synus-link.service \
    /etc/systemd/system/synus-apply.path /etc/systemd/system/synus-apply.service \
    /etc/systemd/system/synus-agent-restart.path /etc/systemd/system/synus-agent-restart.service \
    /etc/systemd/system/synus-agent-stop.path /etc/systemd/system/synus-agent-stop.service
}

start_services() {
  systemctl daemon-reload
  systemctl enable --now synus-apply.path synus-agent-restart.path synus-agent-stop.path >/dev/null
  systemctl enable synus-agent.service synus-link.service >/dev/null
  systemctl restart synus-agent.service

  log "waiting for the agent to answer on 127.0.0.1:${AGENT_PORT}"
  local healthy=0
  for _ in $(seq 1 60); do
    if curl -fsS --proto '=http' --max-time 3 "http://127.0.0.1:${AGENT_PORT}/health" >/dev/null 2>&1; then healthy=1; break; fi
    sleep 2
  done
  if [ "$healthy" -ne 1 ]; then
    journalctl -u synus-agent.service -n 40 --no-pager >&2 || true
    die "the agent did not become healthy; see: journalctl -u synus-agent"
  fi
  systemctl restart synus-link.service
}

finish() {
  local fp
  fp="$(as_link /usr/local/bin/synus-link pubkey --fingerprint)"
  phase done
  log "done. Node is registered; synus-agent (${AGENT_VERSION}) and synus-link are running."
  log "logs: journalctl -u synus-agent -u synus-link -u synus-apply -f"
  cat <<EOF

  ==================================================================
    Node key fingerprint:

        ${fp}

    In the Synus app, confirm that this server shows exactly this
    fingerprint before you add keys or logins to it.
    (Release key: $(fingerprint_b64 "$RELEASE_PUBKEY_B64"))
  ==================================================================

EOF
}

main() {
  parse_args "$@"
  preflight
  setup_accounts
  install_deps
  install_link_binary
  register_node
  install_agent
  install_privileges
  install_units
  start_services
  finish
}

# Everything runs from main so a truncated download cannot execute a partial script.
main "$@"
