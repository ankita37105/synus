#!/usr/bin/env bash
# Synus node bootstrap. Served by the hub as /install.sh.
#
#   curl -fsSL --proto '=https' https://HUB/install.sh | SYNUS_JOIN_TOKEN=<token> sudo --preserve-env=SYNUS_JOIN_TOKEN bash -s -- --hub https://HUB [options]
#   SYNUS_JOIN_TOKEN=<token> sudo --preserve-env=SYNUS_JOIN_TOKEN bash install.sh --hub https://HUB [options]
#   (already root: drop the `sudo --preserve-env=SYNUS_JOIN_TOKEN` part)
#
# Supported: Ubuntu 22.04+ / Debian 12+,
# amd64 or arm64, systemd, run as root. Idempotent: re-running upgrades packages, units and
# the link binary and keeps an existing registration (see --reregister).
#
# Accounts and trust boundaries
#   synus        runs the agent (synus-agent.service). Owns /home/synus (agent home /home/synus/.synus).
#                Lingering is enabled, so apps the agent starts with `synus-app` run in synus's own
#                systemd user manager and survive agent restarts.
#   synus-link   runs the link daemon (synus-link.service). Owns /var/lib/synus-link (0700): the node's
#                X25519 private key, node token, replay state and the installed agent version. The agent
#                unit cannot see this directory (InaccessiblePaths=), and the agent account cannot read it.
#                Member of systemd-journal, so it can return service logs for diagnostics.
#   synus-spool  group of both; /var/spool/synus is the only hand-off. synus-link never writes the agent
#                home itself: it queues jobs that synus-apply.service performs as `synus`.
#   No sudo for either account (root actions go through the approval-gated broker). The link restarts/stops the agent through
#   trigger files watched by root-owned systemd .path units that each run one fixed systemctl command.
#
# Supply chain
#   No release signing keys. Trust model: the hub is trusted over HTTPS (https only; plain http only with
#   --insecure-dev for localhost), and every download (synus-link binary, agent bundle) is verified against
#   the sha256 the hub announces (X-Synus-SHA256 here, the `update` frame later). Updates are automatic:
#   the hub announces new agent/link versions and the node installs them side by side with health checks
#   and automatic rollback. A compromised hub could therefore push code to nodes: protect the hub.
#   synus-link updates itself through the root-owned synus-link-swap.path/.service units installed below.
#   uv is pinned by version and sha256. The agent itself needs CPython 3.14 (every core dependency
#   is gated python_version >= '3.14' and uv.lock only resolves there): `synus-link install-bundle`
#   fetches it with uv (checksums verified by uv) as `synus`, then runs
#   `uv sync --locked --no-dev --python 3.14 --extra messaging` into a per-version venv
#   (versions/<v>/.venv), after the bundle's own scripts/synus/preflight.sh --json passed. The same
#   preflight also runs here BEFORE the join token is redeemed, so a host that cannot run the agent
#   fails early and the token stays valid. See scripts/synus/REQUIREMENTS.md in the agent bundle.
#
# Progress and errors
#   Everything is also written to /var/log/synus-install.log (root only). Lines the Synus app reads:
#     [synus-install] SYNUS_PHASE <connecting|installing_deps|installing_agent|starting|done>
#     [synus-install] SYNUS_ERROR <code> <message>      (stderr, right before a non-zero exit)
#     [synus-install] still working: <step> (<n>s)    (heartbeat every 30 s during long steps)
#   Phases and errors are also sent (best effort) to POST <hub>/api/node/install-report.
#   Exit codes: 0 ok; 1 install failed; 2 bad usage; 3 the link is connected but the agent is missing
#   or unhealthy (the Synus app can retry the agent install through the link).
#
# Installed helpers
#   /usr/local/bin/synus             operator CLI: synus status|logs|restart|fingerprint|doctor|uninstall
#   /usr/local/bin/synus-app         for the agent: run long-lived apps that survive agent restarts
#   /usr/local/sbin/synus-uninstall  the uninstaller (also served by the hub as /uninstall.sh)
#
# Options
#   --hub URL           hub base URL, https only (or env SYNUS_HUB_URL)
#   --version V         agent bundle version (default: latest)
#   --with-docker       also install Docker (adds `synus` to the docker group = root-equivalent; this
#                       also defeats the agent/link separation, since containers can mount any path)
#   --allow-apt         deprecated and ignored (apt and other root actions ask for approval in chat)
#   --with-browser      install the system libraries the agent's headless browser (Chromium) needs
#   --swap auto|off     auto (default): create a 2 GB swapfile (/swapfile.synus) when RAM < 2 GB
#   --no-swap           same as --swap off
#   --reregister        replace this server's registration (needs a new join token); also required when
#                       the server is registered with a different hub
#   --insecure-dev      allow http://localhost hub (testing only)
#   --join-token T      DEPRECATED: visible in the process list; use the SYNUS_JOIN_TOKEN env var
#   -h, --help          show this help
#   A bare first argument is still accepted as the join token (deprecated, same reason).
#
# Proxies: http(s)_proxy, no_proxy, ALL_PROXY, UV_INDEX_URL, UV_DEFAULT_INDEX, UV_EXTRA_INDEX_URL,
# UV_PYTHON_INSTALL_MIRROR, UV_NATIVE_TLS and PIP_INDEX_URL are passed to uv and kept for later updates
# in /etc/synus/proxy.env (root only). With sudo, preserve them too (sudo --preserve-env=SYNUS_JOIN_TOKEN,https_proxy).
# sh -c snippets below are single-quoted on purpose: they expand $1 / $@ in the child, not here.
# shellcheck disable=SC2016
set -eEuo pipefail
# The synus-host-update unit runs this with no $HOME; tools it calls (uv, git, synus-link) need one.
export HOME="${HOME:-/root}"

# The hub substitutes this placeholder when serving the script.
HUB_URL_DEFAULT="__SYNUS_HUB_URL__"

# Pinned third-party installer (verify before bumping: sha256 from the official release's
# uv-<target>.tar.gz.sha256 files). The agent requires uv >= 0.11.
UV_VERSION="0.13.7"
# shellcheck disable=SC2034  # read indirectly as UV_SHA256_${ARCH}
UV_SHA256_amd64="c5221ff41b7892bfc223543883600125f6a47fe845093e0f5bdff4f359196d83"
# shellcheck disable=SC2034
UV_SHA256_arm64="71279f8d3c67241e807b9d8db872d1bf541579fb9f08b7d1eb1682196d1e57dc"

INSTALLER_VERSION="2"
SYNUS_USER="synus"
LINK_USER="synus-link"
SPOOL_GROUP="synus-spool"
SYNUS_HOME_DIR="/home/${SYNUS_USER}"
SYNUS_HOME="${SYNUS_HOME_DIR}/.synus"
SYNUS_WORKDIR="${SYNUS_HOME_DIR}/synus"
LINK_STATE="/var/lib/synus-link"
SPOOL="/var/spool/synus"
# Private Vault daemon (synus-vaultd): own account, own state dir, socket shared with the agent through VAULT_GROUP.
VAULT_USER="synus-vault"
VAULT_GROUP="synus-agent-vault"
VAULT_STATE="/var/lib/synus-vault"
VAULT_SOCK_DIR="/run/synus"
# The vault's own headless browser (logins are typed there, never into the agent's browser): own account, own profile dir,
# and a root-owned copy of the Chromium binary (the agent can write its own).
VAULT_BROWSER_USER="synus-vault-browser"
VAULT_BROWSER_STATE="/var/lib/synus-vault-browser"
VAULT_BROWSER_DIR="/opt/synus-vault-browser"
# Answers to cron approvals: written by synus-link only, readable by the agent (0755), so the agent
# can see the user's answer but never forge one. Outside ${LINK_STATE} because that is 0700.
CRON_DECISIONS="/var/lib/synus-cron-decisions"
# Run attachments: written by synus-link, read by the agent (group synus). setgid keeps the group.
INBOX="/var/lib/synus-inbox"
# Files the agent makes for the chat: written by the agent (synus), read and moved aside by synus-link
# (group synus-link, because ProtectHome hides /home/synus from the link). setgid keeps the group on new files.
OUTBOX="/var/lib/synus-outbox"
# Mission cycle reports (synus-mission): written by the agent (synus), read and removed by synus-link
# (group synus-link, setgid), same layout as the outbox: ProtectHome hides ~/.synus/missions from the link.
MISSIONS="/var/lib/synus-missions"
# One-run Bypass grants: written only by synus-link inside its RuntimeDirectory (/run/synus-link, group
# synus-spool via the link), read by the agent through ${SPOOL_GROUP}; the agent cannot write them.
BYPASS_GRANTS="/run/synus-link/grants"
ETC_DIR="/etc/synus"
PROXY_ENV="${ETC_DIR}/proxy.env"
INSTALL_LOG="/var/log/synus-install.log"
SWAPFILE="/swapfile.synus"
SWAP_MB=2048
AGENT_PORT="8650"
# synus-agent.service resource limits (scale round, contract 6.1). MemoryHigh is soft: past it the kernel
# reclaims and throttles the agent's cgroup instead of OOM-killing it, so one runaway job slows down rather
# than taking the box (and every other run) with it. TasksMax counts threads too; the systemd default
# (15% of pid_max, often ~4915) is too low for 100+ helpers each with tool/browser threads.
# Override at install time with SYNUS_AGENT_MEMORY_HIGH / SYNUS_AGENT_TASKS_MAX, or for good with a drop-in
# in /etc/systemd/system/synus-agent.service.d/ (installs and host updates rewrite the main unit, never drop-ins).
AGENT_MEMORY_HIGH="${SYNUS_AGENT_MEMORY_HIGH:-90%}"
AGENT_TASKS_MAX="${SYNUS_AGENT_TASKS_MAX:-32768}"
SAFE_PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
APT_OPTS=(-o DPkg::Lock::Timeout=600 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold)
PASS_VARS="http_proxy https_proxy no_proxy HTTP_PROXY HTTPS_PROXY NO_PROXY ALL_PROXY all_proxy UV_INDEX_URL UV_DEFAULT_INDEX UV_EXTRA_INDEX_URL UV_PYTHON_INSTALL_MIRROR UV_NATIVE_TLS PIP_INDEX_URL"

JOIN_TOKEN="${SYNUS_JOIN_TOKEN:-}"
HUB_URL="${SYNUS_HUB_URL:-}"
VERSION="latest"
WITH_DOCKER=0
ALLOW_APT=0
WITH_BROWSER=0
VAULT_BROWSER_INSTALL=1
SWAP_MODE="auto"
REREGISTER=0
INSECURE_DEV=0
AUTO_UPDATE_OFF=0
VAULT_FP=""  # expected fingerprint of the user's vault signing key (--vault-fp), written to vaultd.json
TMP=""
NODE_TOKEN=""
ARCH=""
UV_TARGET=""
OS_ID=""
OS_NAME=""
OS_CODENAME=""
RELEASE_AGENT_VERSION=""     # versions listed in the hub's active release (GET /api/node/release); "" on old hubs
RELEASE_LINK_VERSION=""
PREV_AGENT_VERSION=""        # agent version `current` pointed at before this run (the rollback target)
AGENT_NEW_INSTALL=0          # 1 when this run activated a different agent version
BUNDLE_VERSION=""
BUNDLE_SHA=""
API_KEY=""
LINK_VERSION=""
AGENT_VERSION=""
AGENT_PROBLEM=""             # agent_missing | agent_install_failed | agent_unhealthy: the link still starts so the app can retry
AGENT_PROBLEM_MSG=""
CUR_PHASE="connecting"
STEP_CODE="install_failed"   # error code reported if a command fails unexpectedly in the current step
PASS_ENV=()
SEEN_TOKENS=()               # literal tokens to scrub from anything reported to the hub

log()   { printf '[synus-install] %s\n' "$*"; }
warn()  { printf '[synus-install] WARNING: %s\n' "$*" >&2; }
phase() { CUR_PHASE="$1"; printf '[synus-install] SYNUS_PHASE %s\n' "$1"; report "" ""; }
# fail <code> <message>: print the human line and the machine line, report, exit 1.
fail() {
  local code="$1"; shift
  trap - ERR
  printf '[synus-install] ERROR: %s\n' "$*" >&2
  printf '[synus-install] SYNUS_ERROR %s %s\n' "$code" "$*" >&2
  # Inside a command substitution only the subshell exits; the caller then fails and reports.
  if [ "${BASH_SUBSHELL:-0}" -eq 0 ]; then report "$code" "$*"; fi
  exit 1
}
die() { fail "$STEP_CODE" "$*"; }

# ERR trap: an unexpected failing command (set -e) still produces a SYNUS_ERROR line and a report.
on_err() {
  local rc="$1" line="$2" cmd="$3"
  [ "${BASH_SUBSHELL:-0}" -eq 0 ] || exit "$rc"
  fail "$STEP_CODE" "command failed (exit ${rc}, line ${line}): ${cmd:0:200}"
}
on_exit() {
  if [ -n "$TMP" ]; then rm -rf "$TMP"; fi
}

usage() {
  # Printed from here, not read from $0: under `curl ... | bash -s` there is no script file.
  cat <<'USAGE'
Synus node installer

  curl -fsSL --proto '=https' https://HUB/install.sh | SYNUS_JOIN_TOKEN=<token> sudo --preserve-env=SYNUS_JOIN_TOKEN bash -s -- --hub https://HUB [options]

Options
  --hub URL           hub base URL, https only (or env SYNUS_HUB_URL)
  --version V         agent bundle version (default: latest)
  --with-docker       also install Docker (adds `synus` to the docker group = root-equivalent)
  --allow-apt         deprecated, ignored (system changes, including apt, ask for approval in chat)
  --with-browser      install the system libraries the agent's headless browser needs
  --no-vault-browser  do not download Chromium for the vault's own browser (vault logins then stay off)
  --swap auto|off     auto (default): create a 2 GB swapfile when RAM < 2 GB
  --no-swap           same as --swap off
  --reregister        replace this server's registration (needs a new join token)
  --insecure-dev      allow an http://localhost hub (testing only)
  --no-auto-update    do not apply installer updates automatically after the hub is redeployed (/etc/synus/auto-update = off)
  --vault-fp FP       fingerprint of your Private Vault signing key (the app adds it): the vault daemon then trusts only that key
  -h, --help          show this help

Supported: Ubuntu 22.04+ / Debian 12+, amd64 or arm64, systemd, run as root.
Log: /var/log/synus-install.log. Afterwards: `synus status`, `synus logs`, `synus uninstall`.
USAGE
}
usage_error() {
  printf '[synus-install] ERROR: %s\n' "$*" >&2
  printf '[synus-install] SYNUS_ERROR bad_args %s\n' "$*" >&2
  usage >&2
  exit 2
}

# ---- helpers -------------------------------------------------------------------------------------

# Run as the agent / link user with a clean, explicit environment (plus proxy / index settings).
as_synus() {
  runuser -u "$SYNUS_USER" -- env -i "HOME=${SYNUS_HOME_DIR}" "SYNUS_HOME=${SYNUS_HOME}" "HERMES_HOME=${SYNUS_HOME}" \
    "SYNUS_WORKDIR=${SYNUS_WORKDIR}" "LANG=C.UTF-8" "PATH=/usr/local/bin:/usr/bin:/bin:${SYNUS_HOME_DIR}/.local/bin" \
    "${PASS_ENV[@]}" "$@"
}
as_link() {
  runuser -u "$LINK_USER" -- env -i "HOME=${LINK_STATE}" "SYNUS_HOME=${SYNUS_HOME}" "SYNUS_LINK_STATE=${LINK_STATE}" \
    "SYNUS_SPOOL=${SPOOL}" "LANG=C.UTF-8" "PATH=/usr/local/bin:/usr/bin:/bin" "${PASS_ENV[@]}" "$@"
}

# Refuse to operate on a path that is a symlink (an unprivileged owner could point it anywhere).
no_symlink() { local p; for p in "$@"; do [ -L "$p" ] && die "refusing to use $p: it is a symlink"; done; return 0; }

# with_heartbeat <what> <external command...>: run it, printing a line every 30 s so a watcher (the
# SSH session, the Synus app) can tell a slow step from a hung one. Returns the command's status.
with_heartbeat() {
  local what="$1"; shift
  local start="$SECONDS" rc=0 hb
  (
    trap - ERR EXIT
    n=0
    while :; do
      sleep 5 || exit 0
      n=$((n + 5))
      [ $((n % 30)) -ne 0 ] || printf '[synus-install] still working: %s (%ss)\n' "$what" "$((SECONDS - start))"
    done
  ) &
  hb=$!
  "$@" || rc=$?
  kill "$hb" 2>/dev/null || true
  wait "$hb" 2>/dev/null || true
  return "$rc"
}

apt_get() { apt-get "${APT_OPTS[@]}" "$@"; }

# apt-get update, retried: on a fresh VPS unattended-upgrades often holds the lists lock for a while.
apt_update() {
  local i
  for i in 1 2 3 4 5; do
    if with_heartbeat "apt-get update" apt-get "${APT_OPTS[@]}" update -y; then return 0; fi
    warn "apt-get update failed (attempt ${i}/5); retrying in 20 s"
    sleep 20
  done
  fail apt_failed "apt-get update failed (check the server's network and apt sources)"
}

# has_candidate <pkg>: apt knows an installable version.
has_candidate() {
  local c
  c="$(apt-cache policy "$1" 2>/dev/null | awk '/Candidate:/ {print $2; exit}')"
  [ -n "$c" ] && [ "$c" != "(none)" ]
}

# pick_pkg <name>: prints the name, or its 64-bit time_t variant (<name>t64, Ubuntu 24.04+), or nothing.
pick_pkg() {
  if has_candidate "${1}t64"; then printf '%st64' "$1"
  elif has_candidate "$1"; then printf '%s' "$1"
  fi
}

# json_str <value>: a JSON string literal (no jq: also used before jq is installed).
json_str() {
  local s="$1"
  s="${s//\\/\\\\}"; s="${s//\"/\\\"}"; s="${s//$'\n'/\\n}"; s="${s//$'\r'/}"; s="${s//$'\t'/ }"
  s="$(printf '%s' "$s" | tr -d '\000-\010\013\014\016-\037')"
  printf '"%s"' "$s"
}
json_bool() { if [ "$1" -eq 1 ]; then printf true; else printf false; fi; }

# Scrub anything that looks like a credential from text that leaves the machine (and the tokens this
# installer has seen, literally).
redact() {
  local s t
  s="$(sed -E 's/(bearer|token|api[_-]?key|secret|password|passwd)([" ]*[=:][" ]*| +)[^ "]+/\1\2[redacted]/Ig')"
  for t in "${SEEN_TOKENS[@]}"; do [ -z "$t" ] || s="${s//"$t"/[redacted]}"; done
  printf '%s\n' "$s"
}

# report <error-code> <message>: best effort POST <hub>/api/node/install-report. Never fails the install.
# Contract (U01 / docs/SYNUS-API.md): Authorization: Bearer <node token once registered, else join token>;
# JSON {"phase", "error", "error_code", "log_tail", "os", "arch", "link_version", "agent_version",
# "installer_version", "install_opts":{...}}. "error" is empty while things go well; phase "done" with an
# empty error is success; phase "done" with error_code agent_missing|agent_install_failed|agent_unhealthy
# means the link is connected but the agent needs a retry. log_tail (last 60 log lines, redacted, <= 8 KiB)
# is only sent with an error.
report() {
  local code="$1" msg="$2" tok="${NODE_TOKEN:-$JOIN_TOKEN}"
  [ -n "$tok" ] && [ -n "$HUB_URL" ] && command -v curl >/dev/null 2>&1 || return 0
  local proto="=https" tail_txt="" body
  [ "$INSECURE_DEV" -eq 1 ] && proto="=https,http"
  if [ -n "$code" ] && [ -r "$INSTALL_LOG" ]; then
    tail_txt="$(tail -n 60 "$INSTALL_LOG" 2>/dev/null | redact | tail -c 8192 || true)"
  fi
  body="{\"phase\":$(json_str "$CUR_PHASE"),\"error\":$(json_str "$(printf '%s' "$msg" | redact | head -c 1000)")"
  body+=",\"error_code\":$(json_str "$code"),\"log_tail\":$(json_str "$tail_txt")"
  body+=",\"os\":$(json_str "$OS_NAME"),\"arch\":$(json_str "$ARCH"),\"link_version\":$(json_str "$LINK_VERSION")"
  body+=",\"agent_version\":$(json_str "$AGENT_VERSION"),\"installer_version\":$(json_str "$INSTALLER_VERSION")"
  body+=",\"install_opts\":{\"allow_apt\":$(json_bool "$ALLOW_APT"),\"with_docker\":$(json_bool "$WITH_DOCKER")"
  body+=",\"with_browser\":$(json_bool "$WITH_BROWSER"),\"swap\":$(json_str "$SWAP_MODE"),\"reregister\":$(json_bool "$REREGISTER")}}"
  local data=(--data-binary "$body")
  if [ -n "$TMP" ] && [ -d "$TMP" ]; then
    printf '%s' "$body" > "$TMP/report.json"
    data=(--data-binary "@$TMP/report.json")
  fi
  # The token goes through a curl config on stdin, never on the command line (ps).
  printf 'header = "Authorization: Bearer %s"\n' "$tok" |
    curl --silent --output /dev/null --proto "$proto" --proto-redir "$proto" --tlsv1.2 --connect-timeout 5 --max-time 10 \
      -H 'Content-Type: application/json' "${data[@]}" -K - "${HUB_URL}/api/node/install-report" \
      >/dev/null 2>&1 || true
  return 0
}

# curl for third-party downloads: https only, also on redirects.
curl_https() {
  curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --tlsv1.2 \
    --retry 3 --retry-delay 2 --connect-timeout 20 "$@"
}

# hub_fetch_code <url> <outfile> [bearer-token]: prints the HTTP status (000 = no response) and never
# fails. Response headers land in $TMP/headers. The token is passed through a curl config on stdin.
hub_fetch_code() {
  local url="$1" out="$2" token="${3:-}" proto="=https" code=""
  [ "$INSECURE_DEV" -eq 1 ] && proto="=https,http"
  local args=(--silent --show-error --location --proto "$proto" --proto-redir "$proto" --tlsv1.2
    --retry 3 --retry-delay 2 --connect-timeout 20 --max-filesize 1073741824 -D "$TMP/headers" -o "$out"
    -w '%{http_code}')
  : > "$TMP/headers"
  if [ -n "$token" ]; then
    code="$(printf 'header = "Authorization: Bearer %s"\n' "$token" | curl "${args[@]}" -K - "$url" 2>"$TMP/curl.err" || true)"
  else
    code="$(curl "${args[@]}" "$url" 2>"$TMP/curl.err" || true)"
  fi
  printf '%s' "${code:-000}"
}
# hub_fetch <url> <outfile> [bearer-token]: like hub_fetch_code, but anything other than 200 is fatal.
hub_fetch() {
  local code
  code="$(hub_fetch_code "$@")"
  [ "$code" = 200 ] || fail download_failed "download failed: ${1%%\?*} (HTTP ${code}): $(fetch_error "$2")"
}
fetch_error() { # short reason for a failed fetch: curl's error and the start of the hub's error body
  { head -c 300 "$TMP/curl.err" 2>/dev/null || true; head -c 300 "$1" 2>/dev/null || true; } |
    tr -d '\000-\010\013-\037' | tr '\n' ' ' | redact
}
header() { # header <name> -> value of the last matching response header
  tr -d '\r' < "$TMP/headers" | awk -F': *' -v h="$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')" 'tolower($1)==h {v=$2} END {print v}'
}
verify_sha() { # verify_sha <file> <expected>
  local want got
  want="$(printf '%s' "$2" | tr 'A-F' 'a-f')"
  [[ "$want" =~ ^[0-9a-f]{64}$ ]] || fail download_failed "no valid sha256 for $(basename "$1")"
  got="$(sha256sum "$1" | awk '{print $1}')"
  [ "$got" = "$want" ] || fail sha_mismatch "sha256 mismatch for $(basename "$1") (expected $want, got $got)"
}

# safe_version <v>: a concrete version usable as a directory name.
safe_version() {
  [[ "${1:-}" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$ ]] && [[ "$1" != *..* ]] && [ "$1" != latest ]
}

# ---- steps ---------------------------------------------------------------------------------------

parse_args() {
  local positional=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --join-token)     [ $# -ge 2 ] || usage_error "--join-token needs a value"
                        warn "--join-token is visible in the process list; use SYNUS_JOIN_TOKEN=... instead"
                        JOIN_TOKEN="$2"; shift 2 ;;
      --hub)            [ $# -ge 2 ] || usage_error "--hub needs a value"; HUB_URL="$2"; shift 2 ;;
      --version)        [ $# -ge 2 ] || usage_error "--version needs a value"; VERSION="$2"; shift 2 ;;
      --with-docker)    WITH_DOCKER=1; shift ;;
      --allow-apt)      ALLOW_APT=1; warn "--allow-apt is deprecated and does nothing: installing packages now asks for approval in chat"; shift ;;
      --with-browser)   WITH_BROWSER=1; shift ;;
      --no-vault-browser) VAULT_BROWSER_INSTALL=0; shift ;;
      --swap)           [ $# -ge 2 ] || usage_error "--swap needs auto or off"
                        case "$2" in auto|off) SWAP_MODE="$2" ;; *) usage_error "--swap must be auto or off" ;; esac
                        shift 2 ;;
      --swap=*)         case "${1#--swap=}" in auto|off) SWAP_MODE="${1#--swap=}" ;; *) usage_error "--swap must be auto or off" ;; esac
                        shift ;;
      --no-swap)        SWAP_MODE="off"; shift ;;
      --reregister)     REREGISTER=1; shift ;;
      --no-sudo-apt)    shift ;;  # old flag, ignored
      --insecure-dev)   INSECURE_DEV=1; shift ;;
      --no-auto-update) AUTO_UPDATE_OFF=1; shift ;;
      --vault-fp)       [ $# -ge 2 ] || usage_error "--vault-fp needs a value"
                        case "$2" in ""|*[!A-Za-z2-7-]*) usage_error "--vault-fp is not a fingerprint" ;; esac
                        VAULT_FP="$2"; shift 2 ;;
      -h|--help)        usage; exit 0 ;;
      --*)              usage_error "unknown option: $1" ;;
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
  SEEN_TOKENS+=("$JOIN_TOKEN")
  unset SYNUS_JOIN_TOKEN
}

# Proxy / package index settings to pass to uv (as synus) and to keep for later updates.
collect_pass_env() {
  local v val
  PASS_ENV=()
  for v in $PASS_VARS; do
    val="${!v:-}"
    [ -n "$val" ] || continue
    if [[ "$val" =~ [[:space:]\"\'\\\`\$] ]] || [ "${#val}" -gt 1024 ]; then
      warn "ignoring ${v}: it contains spaces, quotes, backslashes or \$"
      continue
    fi
    PASS_ENV+=("${v}=${val}")
  done
}

setup_logging() {
  # Root-only log of every run (appended), for `synus logs install` and failure reports.
  if [ -L "$INSTALL_LOG" ]; then rm -f "$INSTALL_LOG"; fi
  ( umask 077; : >> "$INSTALL_LOG" )
  chmod 600 "$INSTALL_LOG"
  printf '\n===== synus install %s (installer %s) =====\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$INSTALLER_VERSION" >> "$INSTALL_LOG"
  # Line-by-line copy of stdout and stderr into the log, keeping the two streams apart.
  exec > >(tee -a "$INSTALL_LOG") 2> >(tee -a "$INSTALL_LOG" >&2)
}

preflight() {
  [ "$(id -u)" -eq 0 ] || fail not_root "run as root (use sudo, or run the command as root)"
  export PATH="$SAFE_PATH"
  umask 022
  setup_logging
  STEP_CODE="preflight_failed"
  [ -n "$HUB_URL" ] || usage_error "hub URL missing (pass --hub https://...)"
  case "$HUB_URL" in
    https://*) ;;
    http://localhost:*|http://localhost|http://127.0.0.1:*|http://127.0.0.1)
      [ "$INSECURE_DEV" -eq 1 ] || usage_error "plain http is only allowed with --insecure-dev for localhost" ;;
    *) usage_error "hub URL must start with https://" ;;
  esac
  case "$VERSION" in
    latest) ;;
    *[!A-Za-z0-9._+-]*|""|*..*) usage_error "invalid --version" ;;
  esac
  if [ -z "$JOIN_TOKEN" ]; then
    if [ "$REREGISTER" -eq 1 ]; then
      fail join_token_missing "--reregister needs a new join token (SYNUS_JOIN_TOKEN=<token>; create one in the Synus app)"
    fi
    if [ ! -s "${LINK_STATE}/state.json" ] && [ ! -s "${SYNUS_HOME}/link/state.json" ]; then
      fail join_token_missing "join token missing (run with SYNUS_JOIN_TOKEN=<token>; create one in the Synus app)"
    fi
  fi
  [ -r /etc/os-release ] || fail unsupported_os "cannot read /etc/os-release"
  # Read in a subshell: os-release defines VERSION (and more), which must not clobber --version.
  local os_like pretty
  # shellcheck disable=SC1091
  IFS='|' read -r OS_ID OS_NAME OS_CODENAME os_like pretty < <(
    . /etc/os-release
    printf '%s|%s|%s|%s|%s\n' "${ID:-}" "${ID:-unknown} ${VERSION_ID:-}" "${VERSION_CODENAME:-${UBUNTU_CODENAME:-}}" \
      "${ID_LIKE:-}" "${PRETTY_NAME:-unknown}"
  )
  case "${OS_ID} ${os_like}" in
    *debian*|*ubuntu*) ;;
    *) fail unsupported_os "unsupported OS '${pretty}': Ubuntu/Debian only" ;;
  esac
  command -v apt-get >/dev/null || fail unsupported_os "apt-get not found"
  command -v systemctl >/dev/null || fail unsupported_os "systemd is required"
  [ -d /run/systemd/system ] || fail unsupported_os "systemd is not running (PID 1 is not systemd)"
  command -v runuser >/dev/null || fail unsupported_os "runuser (util-linux) is required"
  case "$(uname -m)" in
    x86_64|amd64)  ARCH="amd64"; UV_TARGET="x86_64-unknown-linux-gnu" ;;
    aarch64|arm64) ARCH="arm64"; UV_TARGET="aarch64-unknown-linux-gnu" ;;
    *) fail unsupported_os "unsupported CPU architecture $(uname -m)" ;;
  esac
  collect_pass_env
  TMP="$(mktemp -d /tmp/synus-install.XXXXXX)"
  chmod 700 "$TMP"
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a NEEDRESTART_SUSPEND=1
  log "installer ${INSTALLER_VERSION} on ${pretty} (${ARCH}), hub ${HUB_URL}"
}

# Small VPSes: installing the agent (uv sync) needs about 1 GiB; with less RAM add a 2 GB swapfile.
setup_swap() {
  STEP_CODE="swap_failed"
  if [ "$SWAP_MODE" != auto ]; then log "swap: not managed (--no-swap)"; return 0; fi
  local mem_mb swap_mb free_mb
  mem_mb=$(( $(awk '/^MemTotal:/ {print $2}' /proc/meminfo) / 1024 ))
  swap_mb=$(( $(awk '/^SwapTotal:/ {print $2}' /proc/meminfo) / 1024 ))
  if awk -v f="$SWAPFILE" '$1==f {found=1} END {exit !found}' /proc/swaps 2>/dev/null; then
    log "swap: ${SWAPFILE} is active"; return 0
  fi
  if [ "$mem_mb" -ge 2048 ] || [ "$swap_mb" -ge "$SWAP_MB" ]; then return 0; fi
  no_symlink "$SWAPFILE"
  if [ -f "$SWAPFILE" ] && grep -q "^${SWAPFILE} .*# synus-swap" /etc/fstab 2>/dev/null &&
     swapon "$SWAPFILE" 2>/dev/null; then
    log "swap: re-enabled ${SWAPFILE}"; return 0
  fi
  free_mb=$(( $(df -Pk / | awk 'NR==2 {print $4}') / 1024 ))
  if [ "$free_mb" -lt $((SWAP_MB + 3072)) ]; then
    warn "only ${mem_mb} MiB RAM, and not enough free disk (${free_mb} MiB) for a ${SWAP_MB} MB swapfile; continuing without"
    return 0
  fi
  log "only ${mem_mb} MiB RAM: creating a ${SWAP_MB} MB swapfile at ${SWAPFILE} (skip with --no-swap)"
  rm -f "$SWAPFILE"
  ( umask 077; : > "$SWAPFILE" )
  chmod 600 "$SWAPFILE"
  if ! fallocate -l "${SWAP_MB}M" "$SWAPFILE" 2>/dev/null; then
    dd if=/dev/zero of="$SWAPFILE" bs=1M count="$SWAP_MB" status=none
  fi
  if mkswap "$SWAPFILE" >/dev/null 2>&1 && swapon "$SWAPFILE" 2>/dev/null; then
    grep -q "^${SWAPFILE} " /etc/fstab 2>/dev/null ||
      printf '%s none swap sw 0 0 # synus-swap (created by the Synus installer)\n' "$SWAPFILE" >> /etc/fstab
    log "swap: ${SWAPFILE} enabled"
  else
    swapoff "$SWAPFILE" 2>/dev/null || true
    rm -f "$SWAPFILE"
    warn "this server does not allow a swapfile (container or filesystem limits); continuing without"
  fi
}

setup_accounts() {
  phase connecting
  STEP_CODE="accounts_failed"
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
  # Private Vault: synus-vault holds the vault keys and records. It is NOT in the synus or synus-link groups;
  # the agent and the link reach it only through its socket (group $VAULT_GROUP, members synus and synus-link).
  getent group "$VAULT_GROUP" >/dev/null || groupadd --system "$VAULT_GROUP"
  if ! id -u "$VAULT_USER" >/dev/null 2>&1; then
    useradd --system --no-create-home --home-dir "$VAULT_STATE" --shell /usr/sbin/nologin --user-group "$VAULT_USER"
  fi
  passwd -l "$VAULT_USER" >/dev/null 2>&1 || true
  # The vault browser is a third account: not the agent, not synus-vault. A browser compromise then reaches neither the
  # agent's files nor the vault's keys.
  if ! id -u "$VAULT_BROWSER_USER" >/dev/null 2>&1; then
    useradd --system --no-create-home --home-dir "$VAULT_BROWSER_STATE" --shell /usr/sbin/nologin --user-group "$VAULT_BROWSER_USER"
  fi
  passwd -l "$VAULT_BROWSER_USER" >/dev/null 2>&1 || true
  local bg
  for bg in "$SYNUS_USER" "$LINK_USER" "$SPOOL_GROUP" "$VAULT_GROUP" "$VAULT_USER"; do
    if id -nG "$VAULT_BROWSER_USER" | tr ' ' '\n' | grep -qx "$bg"; then gpasswd -d "$VAULT_BROWSER_USER" "$bg" >/dev/null; fi
  done
  usermod -a -G "$VAULT_GROUP" "$SYNUS_USER"
  usermod -a -G "$VAULT_GROUP" "$LINK_USER"
  local vg
  for vg in "$SYNUS_USER" "$LINK_USER" "$SPOOL_GROUP"; do
    if id -nG "$VAULT_USER" | tr ' ' '\n' | grep -qx "$vg"; then gpasswd -d "$VAULT_USER" "$vg" >/dev/null; fi
  done
  usermod -a -G "$SPOOL_GROUP" "$SYNUS_USER"
  usermod -a -G "$SPOOL_GROUP" "$LINK_USER"
  # Diagnostics: the link returns service logs (journalctl -u synus-*) to the Synus app.
  if getent group systemd-journal >/dev/null; then usermod -a -G systemd-journal "$LINK_USER"; fi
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
  no_symlink "$VAULT_STATE"
  install -d -m 0700 -o "$VAULT_USER" -g "$VAULT_USER" "$VAULT_STATE"
  chmod 0700 "$VAULT_STATE"
  no_symlink "$VAULT_BROWSER_STATE"
  install -d -m 0700 -o "$VAULT_BROWSER_USER" -g "$VAULT_BROWSER_USER" "$VAULT_BROWSER_STATE"
  chmod 0700 "$VAULT_BROWSER_STATE"
  as_link mkdir -p "$LINK_STATE/ctl" "$LINK_STATE/tmp"
  as_link chmod 700 "$LINK_STATE/ctl" "$LINK_STATE/tmp"
  install -d -m 2770 -o "$LINK_USER" -g "$SPOOL_GROUP" "$SPOOL"
  no_symlink "$CRON_DECISIONS"
  install -d -m 0755 -o "$LINK_USER" -g "$LINK_USER" "$CRON_DECISIONS"
  chmod 0755 "$CRON_DECISIONS"
  no_symlink "$INBOX"
  install -d -m 2750 -o "$LINK_USER" -g "$SYNUS_USER" "$INBOX"
  chmod 2750 "$INBOX"
  no_symlink "$OUTBOX"
  install -d -m 2770 -o "$SYNUS_USER" -g "$LINK_USER" "$OUTBOX"
  chmod 2770 "$OUTBOX"
  no_symlink "$MISSIONS"
  install -d -m 2770 -o "$SYNUS_USER" -g "$LINK_USER" "$MISSIONS"
  chown "$SYNUS_USER:$LINK_USER" "$MISSIONS"
  chmod 2770 "$MISSIONS"
  local d
  for d in jobs processing results blobs tmp; do
    as_link mkdir -p "$SPOOL/$d"
    as_link chmod 2770 "$SPOOL/$d"
  done
  install -d -m 0755 -o root -g root "$ETC_DIR"

  # Proxy / package index settings, kept for later agent and link updates (read by PID 1 only).
  if [ "${#PASS_ENV[@]}" -gt 0 ]; then
    ( umask 077; printf '%s\n' "# Written by the Synus installer: proxy and package index settings." "${PASS_ENV[@]}" > "${PROXY_ENV}.tmp" )
    mv -f "${PROXY_ENV}.tmp" "$PROXY_ENV"
    log "proxy / package index settings saved to ${PROXY_ENV}"
  fi

  # Apps the agent starts with `synus-app` run in synus's own user manager: lingering keeps it alive
  # without a login session, so those apps survive agent restarts (and come back after a reboot).
  if command -v loginctl >/dev/null 2>&1 && loginctl enable-linger "$SYNUS_USER" >/dev/null 2>&1; then
    systemctl start "user@$(id -u "$SYNUS_USER").service" >/dev/null 2>&1 || true
  else
    warn "could not enable lingering for ${SYNUS_USER} (no systemd-logind?); apps the agent starts stop when it restarts"
  fi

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

# An existing registration: keep it, unless it belongs to another hub or --reregister was passed.
check_registration() {
  STEP_CODE="registration_failed"
  as_link test -s "$LINK_STATE/state.json" || return 0
  local reg_hub
  reg_hub="$(as_link jq -r '.hub_url // empty' "$LINK_STATE/state.json" 2>/dev/null || true)"
  reg_hub="${reg_hub%/}"
  if [ "$REREGISTER" -eq 1 ]; then
    log "--reregister: this server's registration (${reg_hub:-unknown hub}) will be replaced"
    return 0
  fi
  if [ -n "$reg_hub" ] && [ "$(lower "$reg_hub")" != "$(lower "$HUB_URL")" ]; then
    fail hub_mismatch "this server is registered with ${reg_hub}, not ${HUB_URL}; re-run with --reregister and a new join token to move it"
  fi
  NODE_TOKEN="$(as_link jq -r '.node_token // empty' "$LINK_STATE/state.json" 2>/dev/null || true)"
  if [ -n "$NODE_TOKEN" ]; then SEEN_TOKENS+=("$NODE_TOKEN"); fi
  if [ -n "$JOIN_TOKEN" ]; then
    log "node already registered; the join token is not used (pass --reregister to replace the registration)"
  fi
}
lower() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]'; }

# Ubuntu cloud images sometimes ship without the universe component (ripgrep, some browser libraries).
ensure_universe() {
  [ "$OS_ID" = ubuntu ] || return 0
  has_candidate ripgrep && return 0
  log "enabling the Ubuntu 'universe' component"
  if command -v add-apt-repository >/dev/null 2>&1; then
    add-apt-repository -y universe >/dev/null 2>&1 || warn "add-apt-repository universe failed"
  else
    local mirror="http://archive.ubuntu.com/ubuntu"
    [ -n "$OS_CODENAME" ] || { warn "unknown Ubuntu codename; not enabling universe"; return 0; }
    [ "$ARCH" = amd64 ] || mirror="http://ports.ubuntu.com/ubuntu-ports"
    printf 'deb %s %s universe\ndeb %s %s-updates universe\ndeb %s %s-security universe\n' \
      "$mirror" "$OS_CODENAME" "$mirror" "$OS_CODENAME" "$mirror" "$OS_CODENAME" > /etc/apt/sources.list.d/synus-universe.list
  fi
  apt_update
}

install_deps() {
  phase installing_deps
  STEP_CODE="apt_failed"
  log "installing system packages"
  apt_update
  ensure_universe
  # Agent requirements (scripts/synus/REQUIREMENTS.md): no distro python3 and no compiler (uv fetches a
  # standalone CPython 3.14 and uv.lock resolves to prebuilt wheels). jq + openssl are for this installer.
  # Node.js and ffmpeg are not needed for the API-server agent (browser/voice features fetch their own or are optional).
  local pkgs=(ca-certificates curl tar gzip xz-utils bash git procps jq openssl) p
  p="$(pick_pkg libstdc++6)"; [ -z "$p" ] || pkgs+=("$p")
  # Optional: fast file search (the agent falls back to grep) and the user bus `synus-app` uses.
  for p in ripgrep dbus-user-session; do
    if has_candidate "$p"; then pkgs+=("$p"); else warn "package ${p} is not available; skipping it"; fi
  done
  with_heartbeat "installing system packages" apt_get install -y --no-install-recommends "${pkgs[@]}" ||
    fail apt_failed "apt-get install failed (${pkgs[*]}); see ${INSTALL_LOG}"

  if [ "$WITH_BROWSER" -eq 1 ]; then install_browser_deps; fi

  STEP_CODE="uv_failed"
  if ! command -v uv >/dev/null 2>&1 || ! uv --version 2>/dev/null | grep -q "^uv ${UV_VERSION}\b"; then
    log "installing uv ${UV_VERSION} (pinned)"
    local uv_sha_var="UV_SHA256_${ARCH}"
    curl_https -o "$TMP/uv.tar.gz" "https://github.com/astral-sh/uv/releases/download/${UV_VERSION}/uv-${UV_TARGET}.tar.gz" ||
      fail download_failed "could not download uv from github.com (check the network or https_proxy)"
    verify_sha "$TMP/uv.tar.gz" "${!uv_sha_var}"
    mkdir -p "$TMP/uv"
    tar -xzf "$TMP/uv.tar.gz" -C "$TMP/uv" --no-same-owner
    install -m 0755 -o root -g root "$TMP/uv/uv-${UV_TARGET}/uv" /usr/local/bin/uv
    install -m 0755 -o root -g root "$TMP/uv/uv-${UV_TARGET}/uvx" /usr/local/bin/uvx
  fi
  command -v uv >/dev/null || fail uv_failed "uv installation failed"
  # uv must be >= 0.11 (the pinned release is). The interpreter (CPython 3.14) is installed per
  # bundle by `synus-link install-bundle` as the agent user, right after the bundle's preflight.
  uv --version | grep -Eq '^uv (0\.1[1-9]|0\.[2-9][0-9]|[1-9])' || fail uv_failed "uv is older than 0.11"

  if [ "$WITH_DOCKER" -eq 1 ]; then
    STEP_CODE="docker_failed"
    log "installing Docker"
    with_heartbeat "installing Docker" apt_get install -y docker.io || fail docker_failed "apt-get install docker.io failed"
    usermod -aG docker "$SYNUS_USER"
    systemctl enable --now docker
  fi
}

# --with-browser: the shared libraries and fonts headless Chromium needs (Playwright's list for Debian/Ubuntu).
install_browser_deps() {
  STEP_CODE="browser_deps_failed"
  log "installing the browser's system libraries (--with-browser)"
  local want=(libnss3 libnspr4 libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 libxkbcommon0 libxcomposite1
    libxdamage1 libxfixes3 libxrandr2 libgbm1 libpango-1.0-0 libcairo2 libasound2 libatspi2.0-0 libglib2.0-0
    libx11-6 libxcb1 libxext6 libdbus-1-3 libexpat1 fonts-liberation fonts-noto-color-emoji) pkgs=() n p
  for n in "${want[@]}"; do
    p="$(pick_pkg "$n")"
    if [ -n "$p" ]; then pkgs+=("$p"); else warn "browser library ${n} is not available; skipping it"; fi
  done
  [ "${#pkgs[@]}" -gt 0 ] || return 0
  if ! with_heartbeat "installing browser libraries" apt_get install -y --no-install-recommends "${pkgs[@]}"; then
    # "soft": the vault browser is optional; a failed apt must not fail (and report) the whole install
    [ "${1:-}" = soft ] && { warn "apt-get install of the browser libraries failed; see ${INSTALL_LOG}"; return 1; }
    fail browser_deps_failed "apt-get install of the browser libraries failed; see ${INSTALL_LOG}"
  fi
}

# The hub's active release (the pinned one after an admin rollback): the exact agent and link versions this
# run installs, so both come from the same release even if a new one is published mid-install. Hubs without
# GET /api/node/release (or any failure here) leave VERSION as given ("latest": whatever the hub serves).
AGENT_FROM_RELEASE=0
fetch_release_manifest() {
  local tok="${NODE_TOKEN:-$JOIN_TOKEN}" code av lv
  [ "$REREGISTER" -eq 1 ] && tok="$JOIN_TOKEN"
  RELEASE_AGENT_VERSION=""
  RELEASE_LINK_VERSION=""
  [ -n "$tok" ] || return 0
  code="$(hub_fetch_code "${HUB_URL}/api/node/release" "$TMP/release.json" "$tok")"
  if { [ "$code" = 401 ] || [ "$code" = 403 ]; } && [ -n "$JOIN_TOKEN" ] && [ "$tok" != "$JOIN_TOKEN" ]; then
    code="$(hub_fetch_code "${HUB_URL}/api/node/release" "$TMP/release.json" "$JOIN_TOKEN")"
  fi
  if [ "$code" != 200 ]; then
    log "the hub did not list its release (HTTP ${code}); installing the versions it serves"
    return 0
  fi
  av="$(jq -r '.agent.version // empty' "$TMP/release.json" 2>/dev/null || true)"
  lv="$(jq -r '.link.version // empty' "$TMP/release.json" 2>/dev/null || true)"
  if ! safe_version "$av" || ! safe_version "$lv"; then
    warn "the hub's release manifest has no valid versions; installing the versions it serves"
    return 0
  fi
  RELEASE_AGENT_VERSION="$av"
  RELEASE_LINK_VERSION="$lv"
  if [ "$VERSION" = latest ] || [ "$AGENT_FROM_RELEASE" -eq 1 ]; then
    VERSION="$av"
    AGENT_FROM_RELEASE=1
  fi
  log "hub release: agent ${av}, synus-link ${lv}"
}

install_link_binary() {
  STEP_CODE="download_failed"
  fetch_release_manifest
  log "downloading synus-link (${ARCH})"
  hub_fetch "${HUB_URL}/api/node/link-binary?os=linux&arch=${ARCH}" "$TMP/synus-link"
  # Trust model: the hub over https; integrity = sha256 announced in X-Synus-SHA256.
  local ver sha
  ver="$(header x-synus-version)"
  sha="$(header x-synus-sha256)"
  verify_sha "$TMP/synus-link" "$sha"
  safe_version "$ver" || fail download_failed "hub did not report a valid synus-link version (X-Synus-Version)"
  if [ -n "$RELEASE_LINK_VERSION" ] && [ "$ver" != "$RELEASE_LINK_VERSION" ]; then
    # A release was published (or pinned) between the two requests: re-read it once.
    fetch_release_manifest
    [ -z "$RELEASE_LINK_VERSION" ] || [ "$ver" = "$RELEASE_LINK_VERSION" ] ||
      fail download_failed "hub served synus-link ${ver}, but its release lists ${RELEASE_LINK_VERSION} (the release changed during the install; run the installer again)"
  fi
  install -m 0755 -o root -g root "$TMP/synus-link" /usr/local/bin/synus-link.new
  mv -f /usr/local/bin/synus-link.new /usr/local/bin/synus-link
  ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-secrets
  ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-delegate
  ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-send-file
  ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-priv
  ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-vaultd   # the Private Vault daemon (dispatch by name)
  rm -f "$ETC_DIR/release.pub" "$ETC_DIR/link-release"   # leftovers of the retired signing-key scheme
  LINK_VERSION="$ver"
  log "synus-link: $(/usr/local/bin/synus-link version) (hub version ${ver})"
}

# Fetch the agent bundle and run its own host preflight BEFORE the join token is redeemed: a server
# that cannot run the agent (too little RAM or disk, old glibc, ...) fails here and the token stays valid.
# The bundle endpoint accepts the (unspent) join token as well as the node token.
fetch_bundle() {
  phase installing_agent
  STEP_CODE="download_failed"
  local tok="${NODE_TOKEN:-$JOIN_TOKEN}"
  [ "$REREGISTER" -eq 1 ] && tok="$JOIN_TOKEN"
  log "downloading agent bundle (${VERSION})"
  local code
  code="$(hub_fetch_code "${HUB_URL}/api/node/bundle?version=${VERSION//+/%2B}" "$TMP/bundle.tar.gz" "$tok")"
  if { [ "$code" = 401 ] || [ "$code" = 403 ]; } && [ -n "$NODE_TOKEN" ] && [ -n "$JOIN_TOKEN" ] && [ "$REREGISTER" -ne 1 ]; then
    # The hub no longer knows this server's stored node token (node deleted in the app, or hub reset) and a
    # fresh join token was supplied: that is a re-registration, not an error.
    log "the hub rejected this server's saved node token; using the new join token to re-register"
    REREGISTER=1
    code="$(hub_fetch_code "${HUB_URL}/api/node/bundle?version=${VERSION//+/%2B}" "$TMP/bundle.tar.gz" "$JOIN_TOKEN")"
  fi
  if [ "$code" = 404 ] && [ "$AGENT_FROM_RELEASE" -eq 1 ]; then
    fail download_failed "the hub no longer serves agent ${VERSION} (a new release was published during the install; run the installer again)"
  fi
  [ "$code" = 200 ] || fail download_failed "download failed: ${HUB_URL}/api/node/bundle (HTTP ${code}): $(fetch_error "$TMP/bundle.tar.gz")"
  BUNDLE_VERSION="$(header x-synus-version)"
  BUNDLE_SHA="$(header x-synus-sha256)"
  [ "$VERSION" = latest ] || BUNDLE_VERSION="${BUNDLE_VERSION:-$VERSION}"
  safe_version "$BUNDLE_VERSION" || fail download_failed "hub did not report a concrete bundle version (X-Synus-Version)"
  [ "$VERSION" = latest ] || [ "$BUNDLE_VERSION" = "$VERSION" ] ||
    fail download_failed "hub served version ${BUNDLE_VERSION}, requested ${VERSION}"
  # Trust model: the hub over https; integrity = sha256 announced in X-Synus-SHA256.
  verify_sha "$TMP/bundle.tar.gz" "$BUNDLE_SHA"

  STEP_CODE="preflight_failed"
  # Only the preflight script is extracted here (as root, into $TMP; one fixed member name).
  local member
  member="$(tar -tzf "$TMP/bundle.tar.gz" 2>/dev/null | grep -E '^[A-Za-z0-9._+-]+/scripts/synus/preflight\.sh$' | head -n1 || true)"
  if [ -z "$member" ]; then
    warn "the agent bundle has no scripts/synus/preflight.sh; skipping the early host check"
    return 0
  fi
  mkdir -p "$TMP/pf"
  tar -xzf "$TMP/bundle.tar.gz" -C "$TMP/pf" --no-same-owner --no-same-permissions "$member"
  if [ ! -f "$TMP/pf/$member" ] || [ -L "$TMP/pf/$member" ]; then fail preflight_failed "could not extract the bundle preflight"; fi
  # A copy the agent user can read ($TMP itself is 0700 root).
  install -m 0644 -o root -g root "$TMP/pf/$member" "${ETC_DIR}/preflight.sh"
  local out rc=0
  out="$(as_synus env "SYNUS_API_SERVER_PORT=${AGENT_PORT}" bash "${ETC_DIR}/preflight.sh" --quiet --install-dir "$SYNUS_HOME" 2>&1)" || rc=$?
  [ -z "$out" ] || printf '%s\n' "$out" | sed 's/^/[synus-install] preflight: /'
  if [ "$rc" -ne 0 ]; then
    local fails
    fails="$(printf '%s\n' "$out" | awk '$1=="FAIL" {$1=""; sub(/^ +/, ""); print}' | head -n 5 | tr '\n' ';')"
    fail preflight_failed "this server cannot run the Synus agent: ${fails:-see the preflight output above} (the join token was not used)"
  fi
  log "host preflight passed"
}

register_node() {
  STEP_CODE="register_failed"
  if as_link test -s "$LINK_STATE/state.json" && [ "$REREGISTER" -ne 1 ]; then
    log "node already registered, keeping existing registration"
  else
    [ -n "$JOIN_TOKEN" ] || fail join_token_missing "join token missing (run with SYNUS_JOIN_TOKEN=<token>)"
    log "registering node with ${HUB_URL}"
    local extra=() rc=0 why
    [ "$INSECURE_DEV" -eq 1 ] && extra+=(--insecure-dev)
    [ "$REREGISTER" -eq 1 ] && extra+=(--force)
    # The token reaches synus-link through stdin -> environment, never through any argv (ps).
    printf '%s' "$JOIN_TOKEN" | as_link sh -c 'SYNUS_JOIN_TOKEN="$(cat)"; export SYNUS_JOIN_TOKEN; exec "$@"' _ \
      /usr/local/bin/synus-link register --hub "$HUB_URL" "${extra[@]}" > "$TMP/register.out" 2>&1 || rc=$?
    redact < "$TMP/register.out" | sed 's/^/[synus-install] /'
    if [ "$rc" -ne 0 ]; then
      why="$(redact < "$TMP/register.out" | tr '\n' ' ' | head -c 300)"
      case "$why" in
        *xpired*|*nvalid*|*" used"*|*nauthorized*|*401*|*403*)
          fail join_token_invalid "the hub refused the join token (expired or already used?): ${why}" ;;
        *) fail register_failed "registration failed: ${why}" ;;
      esac
    fi
  fi
  JOIN_TOKEN=""
  NODE_TOKEN="$(as_link jq -r '.node_token // empty' "$LINK_STATE/state.json")"
  [ -n "$NODE_TOKEN" ] || fail register_failed "registration did not produce a node token"
  SEEN_TOKENS+=("$NODE_TOKEN")
}

# Installs the downloaded bundle. A failure here does not stop the install: the link is still started
# (so the Synus app can retry the agent install through it) and the installer exits 3.
install_agent() {
  STEP_CODE="agent_install_failed"
  local last_ver ver="$BUNDLE_VERSION" sha="$BUNDLE_SHA" have_current=0
  last_ver="$(as_link sh -c 'jq -r ".agent_version // empty" "$1" 2>/dev/null || true' _ "$LINK_STATE/release.json")"
  if as_synus test -x "${SYNUS_HOME}/current/.venv/bin/synus"; then have_current=1; fi
  # The version `current` points at now: the rollback target if the new one does not become healthy.
  PREV_AGENT_VERSION="$(as_synus readlink "${SYNUS_HOME}/current" 2>/dev/null || true)"
  PREV_AGENT_VERSION="${PREV_AGENT_VERSION#versions/}"
  safe_version "$PREV_AGENT_VERSION" || PREV_AGENT_VERSION=""

  # API key: generated once, kept across re-runs (read as the agent user, never by root).
  API_KEY="$(as_synus sh -c 'grep "^API_SERVER_KEY=" "$SYNUS_HOME/.env" 2>/dev/null | tail -n1 | cut -d= -f2-' || true)"
  [ -n "$API_KEY" ] || API_KEY="$(openssl rand -hex 32)"
  [[ "$API_KEY" =~ ^[A-Za-z0-9._~+/=-]{16,256}$ ]] || die "unexpected API_SERVER_KEY format in ${SYNUS_HOME}/.env"

  if [ "$last_ver" = "$ver" ] && as_synus test -x "${SYNUS_HOME}/versions/${ver}/.venv/bin/synus"; then
    log "agent ${ver} already installed"
    AGENT_VERSION="$ver"
  else
    log "installing agent ${ver}: preflight, CPython 3.14, uv sync --locked (this can take several minutes)"
    local stage rc=0
    stage="$(as_synus mktemp -d "${SYNUS_HOME}/.install.XXXXXX")"
    as_synus sh -c 'cat > "$1"' _ "${stage}/bundle.tar.gz" < "$TMP/bundle.tar.gz"
    # Extraction (no links, no traversal, size caps), uv and the overlay installer all run as `synus`.
    # The API key travels on stdin, not argv.
    printf '%s' "$API_KEY" | with_heartbeat "installing the agent (uv sync)" \
      as_synus sh -c 'SYNUS_API_SERVER_KEY="$(cat)"; export SYNUS_API_SERVER_KEY; exec "$@" </dev/null' _ \
        env "SYNUS_API_SERVER_PORT=${AGENT_PORT}" \
        /usr/local/bin/synus-link install-bundle --file "${stage}/bundle.tar.gz" --version "$ver" --sha256 "$sha" || rc=$?
    as_synus rm -rf "$stage"
    if [ "$rc" -eq 0 ]; then
      AGENT_VERSION="$ver"
      if [ "$have_current" -eq 1 ] && [ -n "$PREV_AGENT_VERSION" ] && [ "$PREV_AGENT_VERSION" != "$ver" ]; then AGENT_NEW_INSTALL=1; fi
    elif [ "$have_current" -eq 1 ]; then
      AGENT_PROBLEM="agent_install_failed"
      AGENT_PROBLEM_MSG="agent ${ver} failed to install; the previously installed version keeps running (details above)"
      AGENT_VERSION="$last_ver"
    else
      AGENT_PROBLEM="agent_missing"
      AGENT_PROBLEM_MSG="agent installation failed (host preflight, CPython 3.14 or uv sync --locked; details above); retry from the Synus app"
    fi
    if [ -n "$AGENT_PROBLEM" ]; then
      warn "$AGENT_PROBLEM_MSG"
      printf '[synus-install] SYNUS_ERROR %s %s\n' "$AGENT_PROBLEM" "$AGENT_PROBLEM_MSG" >&2
    fi
  fi

  if [ -n "$AGENT_VERSION" ] && as_synus test -f "${SYNUS_HOME}/.env"; then
    # The agent must only ever listen on loopback, whatever the overlay installer did.
    as_synus grep -qx 'API_SERVER_HOST=127.0.0.1' "${SYNUS_HOME}/.env" ||
      fail agent_unsafe "refusing to continue: API_SERVER_HOST is not 127.0.0.1 in ${SYNUS_HOME}/.env"
    as_synus chmod 600 "${SYNUS_HOME}/.env"
    # Hand the link its copy of the API key and the installed agent version (it cannot read the agent home).
    printf '%s\n' "$API_KEY" | as_link /usr/local/bin/synus-link set-local --agent-version "$AGENT_VERSION" --agent-key-stdin
  else
    # No agent yet: the link still gets the key, so a retried install from the app keeps the same one.
    printf '%s\n' "$API_KEY" | as_link /usr/local/bin/synus-link set-local --agent-key-stdin
  fi
  API_KEY=""
}

install_privileges() {
  phase starting
  STEP_CODE="units_failed"
  # No sudo at all for the Synus accounts. Root actions go through the approval-gated broker
  # (synus-priv). This also removes the grant (and wrapper) left by installers that had --allow-apt.
  rm -f /etc/sudoers.d/synus /usr/local/sbin/synus-apt-install
}

# Operator and agent helpers: /usr/local/bin/synus, /usr/local/bin/synus-app, /usr/local/sbin/synus-uninstall.
install_helpers() {
  STEP_CODE="units_failed"
  cat > "$TMP/synus" <<'CLI'
#!/bin/bash
# synus: operator commands for this Synus server (installed by the Synus installer).
set -euo pipefail
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
STATE=/var/lib/synus-link
HOME_DIR=/home/synus
AGENT_HOME=/home/synus/.synus
UNITS="synus-agent synus-link synus-vaultd synus-vault-exec.socket synus-vault-browser.socket synus-apply.path synus-agent-restart.path synus-agent-stop.path synus-host-uninstall.path synus-link-swap.path synus-host-update.path"
usage() {
  cat <<'EOF'
usage: synus <command>
  status              services, versions, hub and connection
  logs [agent|link|apply|install|all] [-f] [-n N]
                      service logs (default: agent and link, last 100 lines)
  restart [agent|link|all]
  fingerprint         this server's node key fingerprint (compare it in the Synus app)
  doctor              host checks (agent preflight), agent health and recent errors
  uninstall [--purge] [--yes]
  version
EOF
}
need_root() { [ "$(id -u)" -eq 0 ] || { echo "synus: run as root (sudo synus $*)" >&2; exit 1; }; }
jqr() { jq -r "$1 // empty" "$2" 2>/dev/null || true; }
cmd="${1:-status}"; [ $# -eq 0 ] || shift
case "$cmd" in
  status)
    need_root status
    for u in $UNITS; do printf '%-26s %s\n' "$u" "$(systemctl is-active "$u" 2>/dev/null || true)"; done
    printf '%-26s %s\n' "agent version" "$(jqr .agent_version "$STATE/release.json")"
    printf '%-26s %s\n' "link version" "$(synus-link version 2>/dev/null | awk '{print $2}')"
    printf '%-26s %s\n' "hub" "$(jqr .hub_url "$STATE/state.json")"
    printf '%-26s %s\n' "node id" "$(jqr .node_id "$STATE/state.json")"
    if [ -s "$STATE/ctl/link-ok" ]; then
      printf '%-26s %s\n' "last connected" "$(date -u -r "$STATE/ctl/link-ok" +%Y-%m-%dT%H:%M:%SZ)"
    else
      printf '%-26s %s\n' "last connected" "never"
    fi
    if curl -fsS --max-time 3 http://127.0.0.1:8650/health >/dev/null 2>&1; then a=ok; else a="not answering"; fi
    printf '%-26s %s\n' "agent health" "$a"
    ;;
  logs)
    need_root logs
    sel="agent link" follow=() n=100
    while [ $# -gt 0 ]; do
      case "$1" in
        agent|link|apply) sel="$1" ;;
        install) sel=install ;;
        all) sel="agent link apply" ;;
        -f|--follow) follow=(-f) ;;
        -n) n="${2:-100}"; shift ;;
        *) usage >&2; exit 2 ;;
      esac
      shift
    done
    case "$n" in ''|*[!0-9]*) echo "synus: -n needs a number" >&2; exit 2 ;; esac
    if [ "$sel" = install ]; then exec tail -n "$n" "${follow[@]}" /var/log/synus-install.log; fi
    args=()
    for w in $sel; do args+=(-u "synus-${w}.service"); done
    exec journalctl "${args[@]}" -n "$n" --no-pager "${follow[@]}"
    ;;
  restart)
    need_root restart
    case "${1:-all}" in
      agent) systemctl restart synus-agent.service ;;
      link) systemctl restart synus-link.service ;;
      all) systemctl restart synus-agent.service; systemctl restart synus-link.service ;;
      *) usage >&2; exit 2 ;;
    esac
    ;;
  fingerprint)
    need_root fingerprint
    exec runuser -u synus-link -- env -i "HOME=$STATE" "SYNUS_HOME=$AGENT_HOME" "SYNUS_LINK_STATE=$STATE" \
      PATH=/usr/local/bin:/usr/bin:/bin synus-link pubkey --fingerprint
    ;;
  doctor)
    need_root doctor
    pf=/etc/synus/preflight.sh
    if runuser -u synus -- test -r "$AGENT_HOME/current/scripts/synus/preflight.sh"; then pf="$AGENT_HOME/current/scripts/synus/preflight.sh"; fi
    echo "== host checks"
    if runuser -u synus -- test -r "$pf"; then
      runuser -u synus -- env -i "HOME=$HOME_DIR" PATH=/usr/local/bin:/usr/bin:/bin SYNUS_API_SERVER_PORT=8650 \
        bash "$pf" --install-dir "$AGENT_HOME" || true
    else
      echo "no preflight script found"
    fi
    echo "== services"; "$0" status || true
    echo "== recent errors"
    journalctl -u synus-agent.service -u synus-link.service -u synus-apply.service -p warning -n 30 --no-pager || true
    ;;
  uninstall) exec /usr/local/sbin/synus-uninstall "$@" ;;
  version) synus-link version ;;
  -h|--help|help) usage ;;
  *) usage >&2; exit 2 ;;
esac
CLI
  install -m 0755 -o root -g root "$TMP/synus" /usr/local/bin/synus

  cat > "$TMP/synus-app" <<'APP'
#!/bin/bash
# synus-app: run a long-lived app (dev server, bot, worker) as a user service of the `synus` account.
# It runs in synus's own systemd user manager (lingering is on), so it keeps running when the agent
# restarts or updates, and it is restarted if it crashes. Output goes to ~/synus/logs/app-<name>.log.
set -euo pipefail
usage() {
  cat <<'EOF'
usage: synus-app start <name> [--dir DIR] [--env KEY=VALUE]... -- <command> [args...]
       synus-app stop|restart|status <name>
       synus-app logs <name> [-n N]
       synus-app list
<name>: lowercase letters, digits, - and _ (max 40).
EOF
}
uid="$(id -u)"
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$uid}"
if [ -S "$XDG_RUNTIME_DIR/bus" ]; then export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=$XDG_RUNTIME_DIR/bus}"; fi
logdir="${SYNUS_WORKDIR:-$HOME/synus}/logs"
check_manager() {
  [ -S "$XDG_RUNTIME_DIR/systemd/private" ] || [ -S "$XDG_RUNTIME_DIR/bus" ] || {
    echo "synus-app: the user service manager of $(id -un) is not running (an admin can run: loginctl enable-linger $(id -un))" >&2
    exit 1
  }
}
check_name() { [[ "${1:-}" =~ ^[a-z0-9][a-z0-9_-]{0,39}$ ]] || { echo "synus-app: invalid app name '${1:-}'" >&2; exit 2; }; }
cmd="${1:-}"; [ $# -eq 0 ] || shift
case "$cmd" in
  start)
    check_name "${1:-}"; name="$1"; shift
    dir="$PWD" envs=()
    while [ $# -gt 0 ] && [ "$1" != "--" ]; do
      case "$1" in
        --dir) dir="${2:?--dir needs a value}"; shift 2 ;;
        --env) [[ "${2:-}" =~ ^[A-Za-z_][A-Za-z0-9_]*= ]] || { echo "synus-app: --env needs KEY=VALUE" >&2; exit 2; }
               envs+=("--setenv=$2"); shift 2 ;;
        *) usage >&2; exit 2 ;;
      esac
    done
    [ "${1:-}" = "--" ] || { usage >&2; exit 2; }
    shift
    [ $# -ge 1 ] || { usage >&2; exit 2; }
    check_manager
    mkdir -p "$logdir"
    unit="synus-app-${name}.service"
    if systemctl --user is-active --quiet "$unit"; then echo "synus-app: ${name} is already running (use restart, or stop it first)" >&2; exit 1; fi
    systemctl --user reset-failed "$unit" >/dev/null 2>&1 || true
    exec systemd-run --user --quiet --collect --unit "$unit" --description "Synus app ${name}" \
      --working-directory "$dir" -p Restart=on-failure -p RestartSec=3 \
      -p "StandardOutput=append:${logdir}/app-${name}.log" -p "StandardError=append:${logdir}/app-${name}.log" \
      "--setenv=PATH=${PATH}" "--setenv=HOME=${HOME}" "${envs[@]}" -- "$@"
    ;;
  stop|restart|status)
    check_name "${1:-}"; check_manager
    if [ "$cmd" = status ]; then exec systemctl --user status --no-pager "synus-app-$1.service"; fi
    exec systemctl --user "$cmd" "synus-app-$1.service"
    ;;
  logs)
    check_name "${1:-}"; n=100
    if [ "${2:-}" = "-n" ]; then n="${3:-100}"; fi
    case "$n" in ''|*[!0-9]*) echo "synus-app: -n needs a number" >&2; exit 2 ;; esac
    exec tail -n "$n" "${logdir}/app-$1.log"
    ;;
  list) check_manager; exec systemctl --user list-units --all --no-pager --plain 'synus-app-*' ;;
  -h|--help|help) usage ;;
  *) usage >&2; exit 2 ;;
esac
APP
  install -m 0755 -o root -g root "$TMP/synus-app" /usr/local/bin/synus-app

  install_uninstaller
}

# The uninstaller, so `synus uninstall` works without the hub. Served by the hub as /uninstall.sh (same
# trust as this script: the hub over https); falls back to an uninstall.sh next to this script.
install_uninstaller() {
  local code src=""
  code="$(hub_fetch_code "${HUB_URL}/uninstall.sh" "$TMP/uninstall.sh")"
  if [ "$code" = 200 ] && head -n 3 "$TMP/uninstall.sh" | grep -q 'Synus node uninstall'; then
    src="$TMP/uninstall.sh"
  elif [[ "${BASH_SOURCE[0]:-}" == *install.sh ]] && [ -f "${BASH_SOURCE[0]}" ] &&
       [ -f "$(dirname "${BASH_SOURCE[0]}")/uninstall.sh" ]; then
    src="$(dirname "${BASH_SOURCE[0]}")/uninstall.sh"
  fi
  if [ -n "$src" ] && bash -n "$src" 2>/dev/null; then
    install -m 0755 -o root -g root "$src" /usr/local/sbin/synus-uninstall
  else
    warn "could not fetch the uninstaller from ${HUB_URL}/uninstall.sh (HTTP ${code}); \`synus uninstall\` is unavailable until the next update"
  fi
}

# The agent's run cap (gateway.api_server.max_concurrent_runs) for synus-link's capacity report and queue
# text: ProtectHome hides the agent's config.yaml from the link, so the installer passes the value in its
# unit (SYNUS_AGENT_MAX_RUNS). Read as root with awk only (never the agent's own python: the venv is
# agent-writable). The file is agent-writable too, so only a plain 1..10000 number is accepted. Without a
# usable value: the same sizing install_overlay.sh uses (SYNUS_MAX_CONCURRENT_RUNS, else 4 per GB, 8..64).
# Prints nothing for "no cap" (0): the link then falls back to its own default.
agent_max_runs() {
  local cfg="${SYNUS_HOME}/config.yaml" n="" mem_kb
  if [ -f "$cfg" ] && [ ! -L "$cfg" ]; then
    n="$(awk '
      /^[^[:space:]#]/ { top = $1; sec = "" }
      top == "gateway:" && /^  [^[:space:]#]/ { sec = $1 }
      top == "gateway:" && sec == "api_server:" && /^    max_concurrent_runs:[[:space:]]*/ {
        v = $0; sub(/^    max_concurrent_runs:[[:space:]]*/, "", v); sub(/[[:space:]]*(#.*)?$/, "", v); print v; exit
      }' "$cfg" 2>/dev/null || true)"
  fi
  case "$n" in
    0) return 0 ;;
    ''|*[!0-9]*|0*) n="" ;;
    *) [ "${#n}" -le 5 ] && [ "$n" -le 10000 ] || n="" ;;
  esac
  if [ -z "$n" ]; then
    case "${SYNUS_MAX_CONCURRENT_RUNS:-}" in
      ''|*[!0-9]*|0*)
        n=24
        mem_kb="$(awk '/^MemTotal:/ {print $2; exit}' /proc/meminfo 2>/dev/null || true)"
        case "$mem_kb" in
          ''|*[!0-9]*) ;;
          *) n=$(( (mem_kb + 524288) / 1048576 * 4 ))
             [ "$n" -ge 8 ] || n=8
             [ "$n" -le 64 ] || n=64 ;;
        esac ;;
      *) n="$SYNUS_MAX_CONCURRENT_RUNS"
         [ "${#n}" -le 5 ] && [ "$n" -le 10000 ] || n=24 ;;
    esac
  fi
  printf '%s' "$n"
}

install_units() {
  STEP_CODE="units_failed"
  local systemctl agent_hardening link_groups="$SPOOL_GROUP $VAULT_GROUP" link_max_runs_env="" max_runs
  systemctl="$(command -v systemctl)"
  agent_hardening="NoNewPrivileges=true
ProtectSystem=full"
  if getent group systemd-journal >/dev/null; then link_groups="${SPOOL_GROUP} ${VAULT_GROUP} systemd-journal"; fi
  # These values go straight into the unit file: accept only plain systemd sizes/counts, else use the default.
  case "$AGENT_MEMORY_HIGH" in
    infinity) ;;
    *[!0-9KMGT%]*|''|%*|*%?*) warn "ignoring SYNUS_AGENT_MEMORY_HIGH='${AGENT_MEMORY_HIGH}' (want e.g. 90% or 6G); using 90%"; AGENT_MEMORY_HIGH="90%" ;;
  esac
  case "$AGENT_TASKS_MAX" in
    infinity) ;;
    *[!0-9%]*|''|%*|*%?*) warn "ignoring SYNUS_AGENT_TASKS_MAX='${AGENT_TASKS_MAX}' (want a number, N% or infinity); using 32768"; AGENT_TASKS_MAX="32768" ;;
  esac
  log "synus-agent limits: MemoryHigh=${AGENT_MEMORY_HIGH} (soft, no MemoryMax) TasksMax=${AGENT_TASKS_MAX}"
  # Recomputed on every install / host update; the unit is rewritten whole, so the line never duplicates.
  max_runs="$(agent_max_runs)"
  if [ -n "$max_runs" ]; then
    link_max_runs_env="Environment=SYNUS_AGENT_MAX_RUNS=${max_runs}"
    log "synus-link: agent run cap ${max_runs} (SYNUS_AGENT_MAX_RUNS)"
  else
    link_max_runs_env="# SYNUS_AGENT_MAX_RUNS not set: the agent has no run cap (max_concurrent_runs: 0)"
  fi

  cat > /etc/systemd/system/synus-agent.service <<EOF
[Unit]
# Bursts or crash loops must never disable this unit for good (seen on a real VPS).
StartLimitIntervalSec=0
Description=Synus agent
After=network-online.target synus-vaultd.service
Wants=network-online.target
# No agent installed yet (a failed first install): stay down instead of crash-looping.
ConditionPathExists=${SYNUS_HOME}/.env

[Service]
Type=simple
User=${SYNUS_USER}
Group=${SYNUS_USER}
WorkingDirectory=${SYNUS_WORKDIR}
Environment=HOME=${SYNUS_HOME_DIR}
Environment=SYNUS_HOME=${SYNUS_HOME}
Environment=HERMES_HOME=${SYNUS_HOME}
Environment=SYNUS_WORKDIR=${SYNUS_WORKDIR}
Environment=SYNUS_CRON_DECISIONS_DIR=${CRON_DECISIONS}
Environment=SYNUS_OUTBOX=${OUTBOX}
Environment=SYNUS_MISSIONS_DIR=${MISSIONS}
Environment=SYNUS_BYPASS_GRANT_DIR=${BYPASS_GRANTS}
Environment=XDG_RUNTIME_DIR=/run/user/$(id -u "$SYNUS_USER")
Environment=PATH=${SYNUS_HOME}/current/.venv/bin:/usr/local/bin:/usr/bin:/bin:${SYNUS_HOME_DIR}/.local/bin
EnvironmentFile=-${PROXY_ENV}
# The agent loads \$HERMES_HOME/.env itself (as ${SYNUS_USER}); no EnvironmentFile= for it so PID 1 never reads it.
ExecStart=${SYNUS_HOME}/current/.venv/bin/synus gateway run
Restart=on-failure
RestartSec=3
# Everything in this unit's cgroup stops with it. Long-lived apps belong in \`synus-app\` (synus's user
# manager, kept alive by lingering), which a restart of this unit does not touch.
TimeoutStopSec=30
# Scale: many runs and helpers share this cgroup. Soft memory ceiling only (throttle, never OOM-kill the unit
# for crossing it), and enough tasks (threads count) for 100+ helpers. Override with a drop-in, not here.
MemoryAccounting=true
MemoryHigh=${AGENT_MEMORY_HIGH}
TasksAccounting=true
TasksMax=${AGENT_TASKS_MAX}
# 0007: files the agent writes into ${OUTBOX} (setgid, group ${LINK_USER}) must be group-readable and its dirs group-writable.
UMask=0007
PrivateTmp=true
${agent_hardening}
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
ReadWritePaths=-${OUTBOX} -${MISSIONS}
InaccessiblePaths=-${LINK_STATE} -${SPOOL} -${PROXY_ENV} -${INSTALL_LOG} -${VAULT_STATE}

[Install]
WantedBy=multi-user.target
EOF

  cat > /etc/systemd/system/synus-link.service <<EOF
[Unit]
# Bursts or crash loops must never disable this unit for good (seen on a real VPS).
StartLimitIntervalSec=0
Description=Synus link (connects this server to Synus)
After=network-online.target synus-agent.service synus-vaultd.service
Wants=network-online.target
# Uninstall removes state.json; the daemon then stays down (also after reboot).
ConditionPathExists=${LINK_STATE}/state.json

[Service]
Type=simple
User=${LINK_USER}
Group=${LINK_USER}
SupplementaryGroups=${link_groups}
WorkingDirectory=${LINK_STATE}
Environment=HOME=${LINK_STATE}
Environment=SYNUS_HOME=${SYNUS_HOME}
Environment=SYNUS_LINK_STATE=${LINK_STATE}
Environment=SYNUS_SPOOL=${SPOOL}
Environment=SYNUS_INBOX=${INBOX}
Environment=SYNUS_CRON_DECISIONS_DIR=${CRON_DECISIONS}
Environment=SYNUS_OUTBOX=${OUTBOX}
Environment=SYNUS_MISSIONS_DIR=${MISSIONS}
Environment=SYNUS_BYPASS_GRANT_DIR=${BYPASS_GRANTS}
Environment=SYNUS_BYPASS_GRANT_GROUP=${SPOOL_GROUP}
Environment=SYNUS_AGENT_URL=http://127.0.0.1:${AGENT_PORT}
# The agent's config.yaml is under ProtectHome; its run cap is passed here (agent_max_runs).
${link_max_runs_env}
Environment=SYNUS_AGENT_USER=${SYNUS_USER}
Environment=SYNUS_SOCK_GROUP=${SPOOL_GROUP}
EnvironmentFile=-${PROXY_ENV}
RuntimeDirectory=synus-link
RuntimeDirectoryMode=0750
Environment=PATH=/usr/local/bin:/usr/bin:/bin
ExecStart=/usr/local/bin/synus-link run
Restart=on-failure
RestartSec=2
UMask=0077
NoNewPrivileges=true
ProtectSystem=strict
# The broker queue (requests and approvals: write; responses: read). "-" so a missing dir cannot stop the link.
ReadWritePaths=${LINK_STATE} ${SPOOL} -${CRON_DECISIONS} -${INBOX} -${OUTBOX} -${MISSIONS} -/var/spool/synus-broker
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
# @privileged includes @chown; the link needs chown(2) to hand its delegation socket (link.sock) to the
# ${SPOOL_GROUP} group so the agent can reach it. Without CAP_CHOWN it can only pick a group it is in.
SystemCallFilter=@chown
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
TriggerLimitIntervalSec=0
Unit=synus-apply.service

[Install]
WantedBy=multi-user.target
EOF
  cat > /etc/systemd/system/synus-apply.service <<EOF
[Unit]
Description=Apply queued Synus link jobs as ${SYNUS_USER}
# The link queues several jobs in a burst (e.g. on every start); the default start limit (5 in 10s)
# would fail this unit AND its .path for good, and every later chat fails. No start limit.
StartLimitIntervalSec=0

[Service]
Type=oneshot
User=${SYNUS_USER}
Group=${SYNUS_USER}
SupplementaryGroups=${SPOOL_GROUP}
WorkingDirectory=${SYNUS_HOME_DIR}
Environment=HOME=${SYNUS_HOME_DIR}
Environment=SYNUS_HOME=${SYNUS_HOME}
Environment=HERMES_HOME=${SYNUS_HOME}
Environment=SYNUS_OUTBOX=${OUTBOX}
# export_files (helper files for upload) never copies the shared inbox / outbox.
Environment=SYNUS_INBOX=${INBOX}
Environment=SYNUS_WORKDIR=${SYNUS_WORKDIR}
Environment=PATH=/usr/local/bin:/usr/bin:/bin:${SYNUS_HOME_DIR}/.local/bin
EnvironmentFile=-${PROXY_ENV}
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
# Bursts or crash loops must never disable this unit for good (seen on a real VPS).
StartLimitIntervalSec=0
Description=${verb} synus-agent (requested by synus-link)

[Service]
Type=oneshot
ExecStart=${systemctl} ${verb} synus-agent.service
EOF
  done

  # Remote uninstall (the app removed this server): after wiping its own data the link writes ctl/uninstall-host and
  # this root unit runs the same uninstaller as `synus uninstall --yes`, so no Synus unit stays enabled. It runs the
  # uninstaller as a transient unit (not named synus-*) because the uninstaller stops and deletes every synus-* unit,
  # this one included, and must not kill itself half way.
  cat > /etc/systemd/system/synus-host-uninstall.path <<EOF
[Unit]
Description=Synus link request: remove Synus from this server

[Path]
PathModified=${LINK_STATE}/ctl/uninstall-host
Unit=synus-host-uninstall.service

[Install]
WantedBy=multi-user.target
EOF
  cat > /etc/systemd/system/synus-host-uninstall.service <<EOF
[Unit]
Description=Remove Synus from this server (requested by synus-link after the app removed the server)

[Service]
Type=oneshot
ExecStart=/usr/bin/systemd-run --no-block --collect --unit=removal-of-synus /usr/local/sbin/synus-uninstall --yes
EOF

  # synus-link self-update. synus-link (no privileges) downloads and sha256-verifies the new binary into
  # ${LINK_STATE}/tmp/synus-link.new and writes ${LINK_STATE}/ctl/swap-link-request ({"version","sha256"}).
  # This root-owned path unit runs one fixed script that re-checks the sha256, refuses symlinks, atomically
  # replaces /usr/local/bin/synus-link, restarts synus-link and rolls back to the previous binary if the
  # new one has not reconnected to the hub within 60 s.
  cat > "$TMP/synus-link-swap" <<'SWAP'
#!/bin/bash
# synus-link-swap: root helper of synus-link-swap.service (started by synus-link-swap.path).
# Input: $STATE/ctl/swap-link-request {"version","sha256"} and the staged binary $STATE/tmp/synus-link.new,
# both written by the unprivileged synus-link user, so nothing in them is trusted beyond the sha256 that
# is re-checked here on a root-owned copy. Output: $STATE/ctl/swap-link-result {"version","status"}.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 022
STATE="${SYNUS_SWAP_STATE:-/var/lib/synus-link}"
BIN="${SYNUS_SWAP_BIN:-/usr/local/bin/synus-link}"
SYSTEMCTL="${SYNUS_SWAP_SYSTEMCTL:-systemctl}"
WAIT="${SYNUS_SWAP_WAIT:-60}"
CTL="$STATE/ctl"
REQ="$CTL/swap-link-request"
STAGED="$STATE/tmp/synus-link.new"
RESULT="$CTL/swap-link-result"
OK="$CTL/link-ok"
log() { echo "synus-link-swap: $*"; }
work=""
cleanup() { [ -z "$work" ] || rm -rf "$work"; }
trap cleanup EXIT

result() { # result <version> <status>
  # $CTL belongs to the link user, who could plant a symlink at a fixed temp name; mktemp makes a new file.
  local tmp
  tmp="$(mktemp "$CTL/.swap-result.XXXXXX")"
  printf '{"version":"%s","status":"%s"}\n' "$1" "$2" > "$tmp"
  chmod 0644 "$tmp"
  mv -f "$tmp" "$RESULT"
}

[ -f "$REQ" ] && [ ! -L "$REQ" ] || exit 0   # nothing to do (also fires when the request is removed)
raw="$(head -c 4096 "$REQ")"
rm -f "$REQ"
# The request is {"version":"..","sha256":".."} (written by synus-link); values are validated strictly below.
version="$(printf '%s' "$raw" | sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' | head -n1)"
want="$(printf '%s' "$raw" | sed -n 's/.*"sha256": *"\([^"]*\)".*/\1/p' | head -n1 | tr 'A-F' 'a-f')"
[[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$ ]] && [[ "$version" != *..* ]] || { log "invalid version in request"; exit 1; }
[[ "$want" =~ ^[0-9a-f]{64}$ ]] || { log "invalid sha256 in request"; exit 1; }

[ -f "$BIN" ] && [ ! -L "$BIN" ] || { log "$BIN is not a regular file; refusing"; exit 1; }
[ -f "$STAGED" ] && [ ! -L "$STAGED" ] || { log "staged binary missing or not a regular file; refusing"; result "$version" rolled_back; exit 1; }

# Copy without following links into a root-owned directory next to the target (same filesystem),
# then hash and install that copy: the link user can no longer change what is checked.
work="$(mktemp -d "${BIN}.swap.XXXXXX")"
timeout 120 cp --no-dereference --no-preserve=all "$STAGED" "$work/new"
[ -f "$work/new" ] && [ ! -L "$work/new" ] || { log "staged binary is not a regular file; refusing"; result "$version" rolled_back; exit 1; }
got="$(sha256sum "$work/new" | awk '{print $1}')"
if [ "$got" != "$want" ]; then
  log "sha256 mismatch for the staged binary (expected $want, got $got); refusing"
  result "$version" rolled_back
  exit 1
fi
chmod 0755 "$work/new"
[ "$(id -u)" -ne 0 ] || chown root:root "$work/new"

# Keep the running binary for rollback.
cp --no-dereference --preserve=mode,ownership "$BIN" "$work/prev"
mv -f "$work/prev" "$BIN.prev"

rm -f "$OK"
mv -f "$work/new" "$BIN"
log "installed synus-link ${version}; restarting"
"$SYSTEMCTL" restart synus-link.service || true
# synus-vaultd is the same binary (symlink): restart it too when it is installed and running (best effort).
"$SYSTEMCTL" try-restart synus-vaultd.service >/dev/null 2>&1 || true

# The new binary writes the sha256 of its own executable to link-ok once it is connected to the hub.
for _ in $(seq 1 "$WAIT"); do
  if [ -f "$OK" ] && [ ! -L "$OK" ] && [ "$(head -c 200 "$OK" | tr -d ' \r\n')" = "$want" ]; then
    result "$version" ok
    log "synus-link ${version} is connected"
    exit 0
  fi
  sleep 1
done

log "synus-link ${version} did not reconnect within ${WAIT}s; rolling back"
cp --no-dereference --preserve=mode,ownership "$BIN.prev" "$work/rb"
mv -f "$work/rb" "$BIN"
result "$version" rolled_back
"$SYSTEMCTL" restart synus-link.service || true
"$SYSTEMCTL" try-restart synus-vaultd.service >/dev/null 2>&1 || true
exit 1
SWAP
  install -m 0755 -o root -g root "$TMP/synus-link-swap" /usr/local/sbin/synus-link-swap
  cat > /etc/systemd/system/synus-link-swap.path <<EOF
[Unit]
Description=Synus link self-update request

[Path]
PathModified=${LINK_STATE}/ctl/swap-link-request
Unit=synus-link-swap.service

[Install]
WantedBy=multi-user.target
EOF
  cat > /etc/systemd/system/synus-link-swap.service <<EOF
[Unit]
# Bursts or crash loops must never disable this unit for good (seen on a real VPS).
StartLimitIntervalSec=0
Description=Replace /usr/local/bin/synus-link with the verified new binary (requested by synus-link)

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/synus-link-swap
TimeoutStartSec=180
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
EOF
  # Automatic host (installer) updates. After a hub redeploy synus-link learns the sha256 of the hub's new
  # install.sh and writes ${LINK_STATE}/ctl/host-update-request ({"sha256":"<64 hex>"}). This root unit
  # downloads install.sh from the hub itself and runs it ONLY when its sha256 equals the requested one, so the
  # unprivileged link can trigger an update but never choose what root runs. Opt out: --no-auto-update
  # (/etc/synus/auto-update = off). Result: ctl/host-update-result {"sha256","status","at","exit"}.
  # Auto-update switch: --no-auto-update writes off; otherwise on, only when the file is missing (never flips an off).
  mkdir -p /etc/synus
  if [ "$AUTO_UPDATE_OFF" -eq 1 ]; then
    printf 'off\n' > /etc/synus/auto-update
  elif [ ! -e /etc/synus/auto-update ]; then
    printf 'on\n' > /etc/synus/auto-update
  fi
  chown root:root /etc/synus/auto-update
  chmod 0644 /etc/synus/auto-update
  cat > "$TMP/synus-host-update" <<'HUPD'
#!/bin/bash
# synus-host-update: root helper of synus-host-update.service (started by synus-host-update.path).
set -uo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
STATE="${SYNUS_HUPD_STATE:-/var/lib/synus-link}"
CTL="$STATE/ctl"
REQ="$CTL/host-update-request"
RESULT="$CTL/host-update-result"
FLAG=/etc/synus/auto-update
LOCK=/run/synus-host-update.lock
INSTALL_LOG=/var/log/synus-install.log
LINK_USER=synus-link
want=""
work=""
log() { echo "synus-host-update: $*"; { echo "$(date -u +%FT%TZ) synus-host-update: $*" >> "$INSTALL_LOG"; } 2>/dev/null || true; }
cleanup() { [ -z "$work" ] || rm -rf "$work"; }
trap cleanup EXIT

result() { # result <status> <exit>
  local tmp
  [ -d "$CTL" ] && [ ! -L "$CTL" ] || return 0
  tmp="$(mktemp "$CTL/.host-update-result.XXXXXX")" || return 0
  printf '{"sha256":"%s","status":"%s","at":%s,"exit":%s}\n' "$want" "$1" "$(date +%s)" "$2" > "$tmp"
  chown "$LINK_USER:$LINK_USER" "$tmp" 2>/dev/null || true
  chmod 0600 "$tmp"
  mv -f "$tmp" "$RESULT"
}
refuse() { log "refused: $*"; result refused 0; exit 0; }

if [ -f "$FLAG" ] && [ ! -L "$FLAG" ] && [ "$(head -c 50 "$FLAG" | tr -d ' \r\n\t')" = "off" ]; then
  rm -f "$REQ"
  log "automatic host updates are off ($FLAG); ignoring the request"
  exit 0
fi

# The request is written by the unprivileged link: regular file, not a symlink, owned by it, tiny.
[ -f "$REQ" ] && [ ! -L "$REQ" ] || exit 0   # also fires when the request is removed
size="$(stat -c %s "$REQ" 2>/dev/null || echo 99999)"
owner="$(stat -c %U "$REQ" 2>/dev/null || echo '?')"
if [ "$owner" != "$LINK_USER" ] || [ "$size" -gt 4096 ]; then
  rm -f "$REQ"
  refuse "request is not owned by $LINK_USER or is larger than 4 KB"
fi
raw="$(head -c 4096 "$REQ" | tr -d ' \r\n\t')"
rm -f "$REQ"
if [[ "$raw" =~ ^\{\"sha256\":\"([0-9a-fA-F]{64})\"\}$ ]]; then
  want="$(printf '%s' "${BASH_REMATCH[1]}" | tr 'A-F' 'a-f')"
else
  refuse 'malformed request (expected {"sha256":"<64 hex>"})'
fi

exec 9>"$LOCK"
if ! flock -n 9; then refuse "another host update or install is running"; fi

hub_url=""
if [ -f "$STATE/state.json" ] && [ ! -L "$STATE/state.json" ]; then
  if command -v python3 >/dev/null 2>&1; then
    hub_url="$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1])).get("hub_url",""))' "$STATE/state.json" 2>/dev/null || true)"
  elif command -v jq >/dev/null 2>&1; then
    hub_url="$(jq -r '.hub_url // ""' "$STATE/state.json" 2>/dev/null || true)"
  fi
fi
hub_url="${hub_url%/}"
[[ "$hub_url" =~ ^https://[A-Za-z0-9._:-]+(/[A-Za-z0-9._~/-]*)?$ ]] || refuse "hub_url in state.json is missing or not a plain https:// URL"

work="$(mktemp -d /run/synus-host-update.XXXXXX)" || { log "cannot create a temp dir"; result failed 1; exit 1; }
chmod 0700 "$work"
if ! curl --proto '=https' -fsSL -m 120 -o "$work/install.sh" "$hub_url/install.sh"; then
  log "could not download $hub_url/install.sh"
  result failed 1
  exit 1
fi
got="$(sha256sum "$work/install.sh" | awk '{print $1}')"
if [ "$got" != "$want" ]; then
  log "sha256 mismatch (requested $want, hub served $got); not running it"
  result mismatch 0
  exit 1
fi

log "running the installer from $hub_url (sha256 $want)"
rc=0
SYNUS_AUTO_UPDATE=1 timeout 45m env -u SYNUS_JOIN_TOKEN bash "$work/install.sh" --hub "$hub_url" >> "$INSTALL_LOG" 2>&1 || rc=$?
if [ "$rc" -eq 0 ]; then
  log "host update finished"
  result ok 0
  exit 0
fi
log "installer exited with $rc"
result failed "$rc"
exit 1
HUPD
  bash -n "$TMP/synus-host-update" || fail units_failed "internal error: synus-host-update has a syntax error"
  install -m 0755 -o root -g root "$TMP/synus-host-update" /usr/local/sbin/synus-host-update
  cat > /etc/systemd/system/synus-host-update.path <<EOF
[Unit]
Description=Synus host (installer) update request

[Path]
PathModified=${LINK_STATE}/ctl/host-update-request
Unit=synus-host-update.service
TriggerLimitIntervalSec=0

[Install]
WantedBy=multi-user.target
EOF
  cat > /etc/systemd/system/synus-host-update.service <<EOF
[Unit]
# Bursts must never disable this unit for good.
StartLimitIntervalSec=0
Description=Apply the hub's installer update to this server (requested by synus-link, sha256-pinned)

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/synus-host-update
TimeoutStartSec=50min
Nice=10
IOSchedulingClass=idle
EOF
  chmod 644 /etc/systemd/system/synus-host-update.path /etc/systemd/system/synus-host-update.service
  chmod 644 /etc/systemd/system/synus-agent.service /etc/systemd/system/synus-link.service \
    /etc/systemd/system/synus-apply.path /etc/systemd/system/synus-apply.service \
    /etc/systemd/system/synus-agent-restart.path /etc/systemd/system/synus-agent-restart.service \
    /etc/systemd/system/synus-agent-stop.path /etc/systemd/system/synus-agent-stop.service \
    /etc/systemd/system/synus-host-uninstall.path /etc/systemd/system/synus-host-uninstall.service \
    /etc/systemd/system/synus-link-swap.path /etc/systemd/system/synus-link-swap.service
}

# --- broker (U21) ---
# Privileged operations broker (decision 1: scoped root broker, mandatory approval, no full-sudo option).
# /usr/local/sbin/synus-broker is the only root path for system changes the agent asks for. It runs from
# synus-broker.path, accepts only requests synus-link queued after the user approved that exact request
# in chat (single-use grant bound to the request's sha256), and only a fixed verb allowlist (apt,
# allowlisted systemctl units, nginx sites, certbot, ufw, files under /etc/synus-managed).
# Generated from deploy/node/broker/ by render-install-section.sh: edit those files, not this block.
# Idempotent; does not start the agent. Uninstall removes synus-* units and /usr/local/sbin/synus-*.
install_broker() {
  STEP_CODE="broker_failed"
  local spool="/var/spool/synus-broker" state="/var/lib/synus-broker" managed="/etc/synus-managed"
  no_symlink "$spool" "$spool/new" "$spool/requests" "$spool/approvals" "$spool/responses" \
    "$state" "$managed" "$managed/systemd" /usr/local/sbin/synus-broker
  install -d -m 0750 -o root -g "$LINK_USER" "$spool" || fail broker_failed "cannot create $spool"
  install -d -m 0700 -o "$LINK_USER" -g "$LINK_USER" "$spool/new"
  install -d -m 0730 -o root -g "$LINK_USER" "$spool/requests" "$spool/approvals"
  install -d -m 0750 -o root -g "$LINK_USER" "$spool/responses"
  install -d -m 0700 -o root -g root "$state"
  install -d -m 0755 -o root -g root "$managed" "$managed/systemd"

  cat > "$TMP/synus-broker" <<'SYNUS_BROKER_EOF'
#!/bin/bash
# synus-broker: the only root-side executor for system changes the agent asks for on a Synus node.
#
# Run by synus-broker.service (oneshot), started by synus-broker.path when
# /var/spool/synus-broker/requests is not empty. Every request is written by synus-link, and only
# after the user approved that exact request in chat. There is no other way in and no "full sudo" mode.
#
# Trust and layout (created by install.sh):
#   /var/spool/synus-broker            root:synus-link 0750
#     new/        synus-link 0700      the link's staging dir (files are renamed from here)
#     requests/   root:synus-link 0730 <id>.req, one file per request (link can add, not list)
#     approvals/  root:synus-link 0730 <approval_id>, one grant per approved request
#     responses/  root:synus-link 0750 <id>.result and <id>.out, written only by this script
#   /var/lib/synus-broker              root 0700: work copies, used approval ids, lock
#   /etc/synus-managed                 root 0755: files written by the file.write verb
# The agent account (synus) is not in the synus-link group and cannot reach any of these.
#
# Request file (<id>.req), every line ends with \n, exactly in this order:
#   synus-broker-request v1
#   id=<id>                  [a-z0-9][a-z0-9-]{7,63}, equal to the file name without .req
#   verb=<verb>              see the allowlist below
#   arg=<value>              0..32 lines, no control characters
#   data=<base64>            optional, at most 1 MiB decoded (file and nginx site content)
#   approval=<approval_id>   [A-Za-z0-9_-]{22,128}, always the last line
# The request digest is the sha256 of every line before the approval line.
#
# Grant file (approvals/<approval_id>), written by the link when the user approves in chat:
#   synus-broker-approval v1
#   request_id=<id>
#   request_sha256=<digest>
#   expires=<unix seconds>   at most 1 hour ahead
#   ref=<chat approval id>   the approval card the user answered (for the audit log)
# A grant is single-use: it is deleted and its id recorded in /var/lib/synus-broker/used before the
# verb runs, so a replayed or re-sent request is refused even if the verb failed.
#
# Verbs (anything else is refused):
#   apt.install PKG...   apt.remove PKG...   apt.update
#   systemctl.start|stop|restart|enable|status UNIT
#        UNIT is on the allowlist below, or synus-managed-<name>.service whose unit file was written to
#        /etc/synus-managed/systemd/ (it must run as User=synus and use only allowlisted directives).
#   nginx.site NAME (data = server config)   nginx.site_remove NAME
#        writes /etc/nginx/sites-available/synus-NAME.conf, enables it, nginx -t (restores the previous
#        file if the test fails), then reloads nginx.
#   certbot.cert DOMAIN [EMAIL]              certbot --nginx for one domain
#   ufw.allow PORT [tcp|udp]   ufw.deny PORT [tcp|udp]   (deny on 22 is refused)
#   file.write PATH [0644|0640|0600] (data = content)   file.remove PATH   (PATH relative to /etc/synus-managed)
#
# Result file (responses/<id>.result) and the output tail (responses/<id>.out, at most 64 KiB):
#   synus-broker-result v1
#   id=<id>
#   status=ok|refused|failed
#   code=<reason>            ok, or e.g. verb_not_allowed, approval_missing, command_failed
#   exit=<command exit code, -1 if nothing ran>
#   message=<one line>
#
# Every request produces one audit line in the journal (SyslogIdentifier=synus-broker).
# shellcheck disable=SC2015  # "A && B || refuse" is used on purpose: refuse always returns 1.
set -euo pipefail
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077

# The SYNUS_BROKER_* overrides exist for the test suite; the systemd unit sets none of them.
SPOOL="${SYNUS_BROKER_SPOOL:-/var/spool/synus-broker}"
STATE="${SYNUS_BROKER_STATE:-/var/lib/synus-broker}"
CLIENT="${SYNUS_BROKER_CLIENT:-synus-link}"
APP_USER="${SYNUS_BROKER_APP_USER:-synus}"
MANAGED="${SYNUS_BROKER_MANAGED:-/etc/synus-managed}"
NGINX_DIR="${SYNUS_BROKER_NGINX_DIR:-/etc/nginx}"
SYSTEMD_DIR="${SYNUS_BROKER_SYSTEMD_DIR:-/etc/systemd/system}"
APT_GET="${SYNUS_BROKER_APT_GET:-apt-get}"
SYSTEMCTL="${SYNUS_BROKER_SYSTEMCTL:-systemctl}"
NGINX="${SYNUS_BROKER_NGINX:-nginx}"
CERTBOT="${SYNUS_BROKER_CERTBOT:-certbot}"
UFW="${SYNUS_BROKER_UFW:-ufw}"

REQ_DIR="$SPOOL/requests"
APR_DIR="$SPOOL/approvals"
RES_DIR="$SPOOL/responses"
WORK="$STATE/work"
USED="$STATE/used"

MAX_REQ_BYTES=$((2 * 1024 * 1024))
MAX_DATA_BYTES=$((1024 * 1024))
MAX_ARGS=32
MAX_GRANT_TTL=3600
OUT_TAIL_BYTES=65536

# Units the agent may start/stop/restart/enable/status (exact names or the patterns in unit_allowed).
ALLOWED_UNITS="nginx.service apache2.service caddy.service postgresql.service redis-server.service
redis.service valkey-server.service mariadb.service mysql.service memcached.service mongod.service
fail2ban.service certbot.timer"
# Packages apt.remove refuses (removing them can break the node or lock the user out).
PROTECTED_PKGS="apt dpkg bash dash coreutils systemd systemd-sysv init libc6 login passwd sudo
openssh-server openssh-client ufw util-linux base-files ca-certificates curl tar gzip"

log() { printf 'synus-broker: %s\n' "$*"; }

# Printable form of untrusted text for the audit log.
clean() { printf '%s' "$1" | head -c 200 | tr -c 'A-Za-z0-9._:@/+= -' '?'; }

# ---- results ----

R_STATUS=""; R_CODE=""; R_MSG=""; R_EXIT=-1
refuse() { R_STATUS=refused; R_CODE="$1"; R_MSG="$2"; return 1; }
failed() { R_STATUS=failed; R_CODE="$1"; R_MSG="$2"; return 1; }

# respond <id> <out file or empty>: publish the result atomically (rename never follows a symlink).
respond() {
  local id="$1" out="$2" msg
  msg="$(printf '%s' "$R_MSG" | tr -d '\000-\037' | head -c 500)"
  {
    printf 'synus-broker-result v1\n'
    printf 'id=%s\nstatus=%s\ncode=%s\nexit=%s\nmessage=%s\n' "$id" "$R_STATUS" "$R_CODE" "$R_EXIT" "$msg"
  } > "$WORK/$id.result.tmp"
  if [ -n "$out" ] && [ -f "$out" ]; then
    tail -c "$OUT_TAIL_BYTES" "$out" > "$WORK/$id.out.tmp"
  else
    : > "$WORK/$id.out.tmp"
  fi
  chgrp "$CLIENT_GID" "$WORK/$id.result.tmp" "$WORK/$id.out.tmp"
  chmod 0640 "$WORK/$id.result.tmp" "$WORK/$id.out.tmp"
  mv -f "$WORK/$id.out.tmp" "$RES_DIR/$id.out"
  mv -f "$WORK/$id.result.tmp" "$RES_DIR/$id.result"
}

# ---- validation helpers ----

# A trailing "-" would make apt REMOVE that package instead (apt-get install foo-), which would bypass
# the protected list, so it is refused here for install and remove alike.
valid_pkg() { [[ "$1" =~ ^[a-z0-9][a-z0-9+.-]{0,99}$ ]] && [[ "$1" != *- ]]; }
is_protected_pkg() {
  local p
  case "$1" in linux-image-*|linux-generic*|linux-headers-*|systemd-*|libsystemd*) return 0 ;; esac
  for p in $PROTECTED_PKGS; do [ "$1" = "$p" ] && return 0; done
  return 1
}
valid_domain() {
  [ "${#1}" -le 253 ] && [[ "$1" =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$ ]]
}
valid_email() {
  local local_part="${1%@*}" dom="${1##*@}"
  # The local part may not start with "-" (it is passed to certbot as a value, never as an option).
  [[ "$1" == *@* ]] && [[ "$local_part" =~ ^[A-Za-z0-9_%+][A-Za-z0-9._%+-]{0,63}$ ]] && valid_domain "$dom"
}
valid_port() { [[ "$1" =~ ^[0-9]{1,5}$ ]] && [ "$((10#$1))" -ge 1 ] && [ "$((10#$1))" -le 65535 ]; }
valid_site() { [[ "$1" =~ ^[a-z0-9][a-z0-9.-]{0,62}$ ]] && [[ "$1" != *..* ]]; }
# Relative path under $MANAGED: 1..8 components, none starting with a dot (so no "..").
valid_managed_path() {
  local p="$1" c n=0
  [ "${#p}" -le 255 ] || return 1
  [[ "$p" =~ ^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}(/[A-Za-z0-9_][A-Za-z0-9._-]{0,99}){0,7}$ ]] || return 1
  IFS=/ read -r -a parts <<< "$p"
  for c in "${parts[@]}"; do n=$((n + 1)); [[ "$c" != .* ]] || return 1; done
  [ "$n" -ge 1 ]
}
unit_allowed() {
  local u="$1" a
  for a in $ALLOWED_UNITS; do [ "$u" = "$a" ] && return 0; done
  [[ "$u" =~ ^php[0-9]+\.[0-9]+-fpm\.service$ ]] && return 0
  [[ "$u" =~ ^postgresql@[0-9]+-main\.service$ ]] && return 0
  return 1
}
is_managed_unit() { [[ "$1" =~ ^synus-managed-[a-z0-9][a-z0-9-]{0,62}\.service$ ]]; }

# no_symlink_path <base> <relative>: no existing component below base is a symlink.
no_symlink_path() {
  local cur="$1" c
  IFS=/ read -r -a parts <<< "$2"
  for c in "${parts[@]}"; do
    cur="$cur/$c"
    [ ! -L "$cur" ] || return 1
  done
}

# Directives a managed unit may use (anything else is refused, so systemd options that act as root on
# the service's behalf, such as BindPaths, LoadCredential, StandardOutput=file:, EnvironmentFile or
# capabilities, cannot be smuggled in). The service always runs as $APP_USER with its own group.
MANAGED_UNIT_KEYS="Description Documentation After Before Wants Requires PartOf StartLimitIntervalSec
StartLimitBurst Type User Group WorkingDirectory Environment ExecStart ExecStartPre ExecStartPost ExecStop
ExecStopPost ExecReload Restart RestartSec RemainAfterExit TimeoutStartSec TimeoutStopSec KillSignal
LimitNOFILE UMask Nice MemoryMax CPUQuota SyslogIdentifier NoNewPrivileges PrivateTmp ProtectSystem
ProtectHome WantedBy"

# check_managed_unit <file>: only allowlisted sections and directives, runs as $APP_USER, no "+"/"!"
# Exec prefixes, no line continuations.
check_managed_unit() {
  local f="$1" line key val n=0 user="" svc=0 k ok
  while IFS= read -r line || [ -n "$line" ]; do
    n=$((n + 1))
    line="${line%$'\r'}"
    if [[ "$line" =~ [[:cntrl:]] ]]; then refuse unit_invalid "control character on line $n"; return 1; fi
    [[ "$line" =~ ^[[:space:]]*$ || "$line" =~ ^[[:space:]]*[#\;] ]] && continue
    if [ "${line: -1}" = "\\" ]; then refuse unit_invalid "line continuations are not allowed (line $n)"; return 1; fi
    case "$line" in
      "[Unit]"|"[Install]") continue ;;
      "[Service]") svc=1; continue ;;
      \[*) refuse unit_invalid "section not allowed: $(clean "$line")"; return 1 ;;
    esac
    [[ "$line" =~ ^([A-Za-z]+)[[:space:]]*=[[:space:]]*(.*)$ ]] || { refuse unit_invalid "cannot parse line $n"; return 1; }
    key="${BASH_REMATCH[1]}"; val="${BASH_REMATCH[2]}"
    ok=0
    for k in $MANAGED_UNIT_KEYS; do [ "$key" = "$k" ] && { ok=1; break; }; done
    [ "$ok" -eq 1 ] || { refuse unit_directive_not_allowed "directive not allowed in managed units: $(clean "$key")"; return 1; }
    case "$key" in
      User) user="$val" ;;
      Group) [ "$val" = "$APP_USER" ] || { refuse unit_runs_as_root "Group= must be $APP_USER"; return 1; } ;;
      Exec*) if [[ "$val" =~ ^[-@:]*[+!] ]]; then refuse unit_privileged_exec "managed units may not use + or ! Exec prefixes"; return 1; fi ;;
      NoNewPrivileges) case "$val" in yes|true|1|on) ;; *) refuse unit_invalid "NoNewPrivileges cannot be turned off"; return 1 ;; esac ;;
    esac
  done < "$f"
  [ "$svc" -eq 1 ] || { refuse unit_invalid "managed unit has no [Service] section"; return 1; }
  [ "$user" = "$APP_USER" ] || { refuse unit_runs_as_root "managed units must set User=$APP_USER"; return 1; }
}

# run_cmd <out> <timeout seconds> cmd...: run and record the exit code.
run_cmd() {
  local out="$1" secs="$2"; shift 2
  set +e
  timeout --kill-after=30 "$secs" "$@" >> "$out" 2>&1 < /dev/null
  R_EXIT=$?
  set -e
  if [ "$R_EXIT" -ne 0 ]; then
    failed command_failed "the command exited with $R_EXIT"
    return 1
  fi
}

decode_data() { # decode_data <dest>: $DATA (validated base64) -> file
  printf '%s' "$DATA" | base64 -d > "$1" 2>/dev/null || { refuse bad_data "data is not valid base64"; return 1; }
  [ "$(stat -c %s "$1")" -le "$MAX_DATA_BYTES" ] || { refuse data_too_large "data is larger than 1 MiB"; return 1; }
}

# ---- verbs ----

verb_apt() { # verb_apt <install|remove|update> <out>
  local action="$1" out="$2" p
  if [ "$action" = update ]; then
    [ "${#ARGS[@]}" -eq 0 ] || { refuse bad_args "apt.update takes no arguments"; return 1; }
  else
    [ "${#ARGS[@]}" -ge 1 ] || { refuse bad_args "apt.$action needs at least one package"; return 1; }
    for p in "${ARGS[@]}"; do
      valid_pkg "$p" || { refuse bad_package "invalid package name: $(clean "$p")"; return 1; }
      if [ "$action" = remove ] && is_protected_pkg "$p"; then
        refuse protected_package "refusing to remove $p"; return 1
      fi
    done
  fi
  [ -z "${HAVE_DATA:-}" ] || { refuse bad_args "apt verbs take no data"; return 1; }
  local -a opts=(-y -q -o DPkg::Lock::Timeout=600 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold)
  case "$action" in
    update)  run_cmd "$out" 900 env DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a "$APT_GET" "${opts[@]}" update ;;
    install) run_cmd "$out" 2400 env DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a "$APT_GET" "${opts[@]}" install --no-install-recommends "${ARGS[@]}" ;;
    remove)
      # Dependants are removed too, so a harmless-looking package can take a protected one with it.
      # Simulate first and refuse when any protected package appears among the "Remv" lines.
      local sim="$WORK/apt-simulate.out" line pkg
      : > "$sim"
      run_cmd "$sim" 300 env DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a LC_ALL=C "$APT_GET" -s -q remove "${ARGS[@]}" || {
        cat "$sim" >> "$out" 2>/dev/null || true; return 1; }
      while IFS= read -r line; do
        case "$line" in Remv\ *) ;; *) continue ;; esac
        pkg="${line#Remv }"; pkg="${pkg%% *}"; pkg="${pkg%%:*}"
        if is_protected_pkg "$pkg"; then
          refuse protected_package "removing ${ARGS[*]} would also remove protected package $(clean "$pkg")"; return 1
        fi
      done < "$sim"
      rm -f "$sim"
      run_cmd "$out" 1200 env DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a "$APT_GET" "${opts[@]}" remove "${ARGS[@]}" ;;
  esac
}

verb_systemctl() { # verb_systemctl <action> <out>
  local action="$1" out="$2" unit
  [ "${#ARGS[@]}" -eq 1 ] || { refuse bad_args "systemctl.$action needs exactly one unit"; return 1; }
  [ -z "${HAVE_DATA:-}" ] || { refuse bad_args "systemctl verbs take no data"; return 1; }
  unit="${ARGS[0]}"
  if is_managed_unit "$unit"; then
    if [ "$action" != stop ] && [ "$action" != status ]; then
      local src="$MANAGED/systemd/$unit"
      [ -f "$src" ] && [ ! -L "$src" ] && [ ! -L "$MANAGED/systemd" ] || { refuse unit_missing "write $MANAGED/systemd/$unit first"; return 1; }
      cp --no-dereference -- "$src" "$WORK/unit.check" || { failed io_error "could not copy the unit file"; return 1; }
      check_managed_unit "$WORK/unit.check" || return 1
      [ ! -L "$SYSTEMD_DIR/$unit" ] || rm -f -- "$SYSTEMD_DIR/$unit"
      install -m 0644 "$WORK/unit.check" "$SYSTEMD_DIR/$unit" || { failed io_error "could not install the unit file"; return 1; }
      run_cmd "$out" 120 "$SYSTEMCTL" daemon-reload || return 1
    fi
  elif ! unit_allowed "$unit"; then
    refuse unit_not_allowed "unit is not on the allowlist: $(clean "$unit")"; return 1
  fi
  case "$action" in
    status)
      run_cmd "$out" 60 "$SYSTEMCTL" status --no-pager --lines=50 -- "$unit" || true
      # systemctl status exits 3 for an inactive unit; that is still a successful query.
      if [ "$R_EXIT" -le 4 ]; then R_STATUS=ok; R_CODE=ok; R_MSG="status of $unit"; return 0; fi
      return 1 ;;
    *) run_cmd "$out" 300 "$SYSTEMCTL" "$action" -- "$unit" ;;
  esac
}

# check_nginx_site <file>: nginx reads site files as root, so refuse directives that load code, change
# the worker user, or include files outside /etc/nginx (nginx -t would echo their contents back).
# The master process also opens log files and creates temp/cache dirs as root, so those paths are
# restricted too. Checks run on a copy without quotes and backslashes (nginx accepts quoted directive
# names) and match anywhere on a line, so they err on the side of refusing.
check_nginx_site() {
  local f="$1" norm="$WORK/site.norm" tok val
  tr -d "\"'\\\\" < "$f" > "$norm"
  if grep -Eq '(^|[;{}[:space:]])(load_module|user|env|pid|lock_file|working_directory|ssl_engine|lua_[a-z_]*|[a-z_]*_by_lua[a-z_]*|perl[a-z_]*|js_[a-z_]*|[a-z_]*_temp_path|[a-z_]*_cache_path)([;[:space:]]|$)' "$norm"; then
    refuse nginx_directive_not_allowed "site configs may not use load_module, user, env, lua, perl, njs, pid or *_temp_path/*_cache_path directives"; return 1
  fi
  while IFS= read -r tok; do
    val="${tok#*include}"; val="${val#"${val%%[![:space:]]*}"}"; val="${val%;}"; val="${val%"${val##*[![:space:]]}"}"
    if [[ "$val" == *..* ]] || ! [[ "$val" =~ ^(/etc/nginx/)?[A-Za-z0-9_][A-Za-z0-9_./*-]*$ ]]; then
      refuse nginx_include_not_allowed "site configs may only include files under /etc/nginx"; return 1
    fi
  done < <(grep -oE '(^|[;{}[:space:]])include([[:space:]]+[^;]*)?(;|$)' "$norm" || true)
  while IFS= read -r tok; do
    val="${tok#*_log}"; val="${val#"${val%%[![:space:]]*}"}"; val="${val%%[[:space:];]*}"
    case "$val" in
      off|syslog:*|stderr) ;;
      /var/log/nginx/*) [[ "$val" != *..* ]] || { refuse nginx_log_path_not_allowed "log files must be under /var/log/nginx"; return 1; } ;;
      *) refuse nginx_log_path_not_allowed "log files must be under /var/log/nginx"; return 1 ;;
    esac
  done < <(grep -oE '(^|[;{}[:space:]])(access_log|error_log)([[:space:]]+[^;]*)?(;|$)' "$norm" || true)
  rm -f -- "$norm"
}

verb_nginx_site() { # verb_nginx_site <write|remove> <out>
  local mode="$1" out="$2" name avail enabled conf link backup=""
  [ "${#ARGS[@]}" -eq 1 ] || { refuse bad_args "nginx verbs need exactly one site name"; return 1; }
  name="${ARGS[0]}"
  valid_site "$name" || { refuse bad_site "invalid site name: $(clean "$name")"; return 1; }
  avail="$NGINX_DIR/sites-available"; enabled="$NGINX_DIR/sites-enabled"
  [ -d "$avail" ] && [ -d "$enabled" ] && [ ! -L "$avail" ] && [ ! -L "$enabled" ] || { failed nginx_missing "nginx is not installed (no $avail)"; return 1; }
  conf="$avail/synus-$name.conf"; link="$enabled/synus-$name.conf"
  [ ! -L "$conf" ] || rm -f -- "$conf"
  if [ -f "$conf" ]; then backup="$WORK/site.backup"; cp -- "$conf" "$backup"; fi
  if [ "$mode" = write ]; then
    [ -n "${HAVE_DATA:-}" ] || { refuse bad_args "nginx.site needs the config as data"; return 1; }
    decode_data "$WORK/site.new" || return 1
    check_nginx_site "$WORK/site.new" || return 1
    install -m 0644 "$WORK/site.new" "$conf" && ln -sfn -- "$conf" "$link" || { failed io_error "could not write the site config"; return 1; }
  else
    [ -z "${HAVE_DATA:-}" ] || { refuse bad_args "nginx.site_remove takes no data"; return 1; }
    rm -f -- "$link" "$conf"
  fi
  if ! run_cmd "$out" 60 "$NGINX" -t; then
    # Put things back the way they were.
    if [ -n "$backup" ]; then install -m 0644 "$backup" "$conf"; ln -sfn -- "$conf" "$link"
    else rm -f -- "$conf" "$link"; fi
    failed nginx_test_failed "nginx -t failed; the previous config was restored"
    return 1
  fi
  run_cmd "$out" 120 "$SYSTEMCTL" reload-or-restart nginx.service
}

verb_certbot() {
  local out="$1" domain email=""
  [ "${#ARGS[@]}" -ge 1 ] && [ "${#ARGS[@]}" -le 2 ] || { refuse bad_args "certbot.cert needs a domain and an optional email"; return 1; }
  [ -z "${HAVE_DATA:-}" ] || { refuse bad_args "certbot.cert takes no data"; return 1; }
  domain="${ARGS[0]}"
  valid_domain "$domain" || { refuse bad_domain "invalid domain: $(clean "$domain")"; return 1; }
  local -a who=(--register-unsafely-without-email)
  if [ "${#ARGS[@]}" -eq 2 ]; then
    email="${ARGS[1]}"
    valid_email "$email" || { refuse bad_email "invalid email: $(clean "$email")"; return 1; }
    who=(-m "$email")
  fi
  run_cmd "$out" 600 "$CERTBOT" --nginx --non-interactive --agree-tos "${who[@]}" -d "$domain"
}

# ssh_port <port>: sshd is configured to listen on that port.
ssh_port() {
  grep -rhsiE "^[[:space:]]*Port[[:space:]]+$1[[:space:]]*(#.*)?$" /etc/ssh/sshd_config /etc/ssh/sshd_config.d/ 2>/dev/null | grep -q .
}

verb_ufw() { # verb_ufw <allow|deny> <out>
  local action="$1" out="$2" port proto=""
  [ "${#ARGS[@]}" -ge 1 ] && [ "${#ARGS[@]}" -le 2 ] || { refuse bad_args "ufw.$action needs a port and an optional tcp|udp"; return 1; }
  [ -z "${HAVE_DATA:-}" ] || { refuse bad_args "ufw verbs take no data"; return 1; }
  port="${ARGS[0]}"
  valid_port "$port" || { refuse bad_port "invalid port: $(clean "$port")"; return 1; }
  port="$((10#$port))"
  if [ "${#ARGS[@]}" -eq 2 ]; then
    proto="${ARGS[1]}"
    [ "$proto" = tcp ] || [ "$proto" = udp ] || { refuse bad_args "protocol must be tcp or udp"; return 1; }
  fi
  if [ "$action" = deny ] && { [ "$port" -eq 22 ] || ssh_port "$port"; }; then
    refuse protected_port "refusing to block SSH (port $port)"; return 1
  fi
  run_cmd "$out" 60 "$UFW" "$action" "${port}${proto:+/$proto}"
}

verb_file() { # verb_file <write|remove> <out>
  local mode_op="$1" rel dest dir perm=0644
  [ "${#ARGS[@]}" -ge 1 ] || { refuse bad_args "file verbs need a path"; return 1; }
  rel="${ARGS[0]}"
  valid_managed_path "$rel" || { refuse bad_path "path must be relative to $MANAGED (letters, digits, . _ -; no ..)"; return 1; }
  [ -d "$MANAGED" ] && [ ! -L "$MANAGED" ] || { failed managed_dir_missing "$MANAGED is missing"; return 1; }
  no_symlink_path "$MANAGED" "$rel" || { refuse symlink_in_path "a component of the path is a symlink"; return 1; }
  dest="$MANAGED/$rel"; dir="$(dirname -- "$dest")"
  if [ "$mode_op" = remove ]; then
    [ "${#ARGS[@]}" -eq 1 ] && [ -z "${HAVE_DATA:-}" ] || { refuse bad_args "file.remove takes only a path"; return 1; }
    if [ -e "$dest" ] && [ ! -f "$dest" ]; then refuse not_a_file "$rel is not a regular file"; return 1; fi
    rm -f -- "$dest" || { failed io_error "could not remove the file"; return 1; }
    R_EXIT=0; return 0
  fi
  [ "${#ARGS[@]}" -le 2 ] || { refuse bad_args "file.write takes a path and an optional mode"; return 1; }
  if [ "${#ARGS[@]}" -eq 2 ]; then
    perm="${ARGS[1]}"
    case "$perm" in 0644|0640|0600) ;; *) refuse bad_mode "mode must be 0644, 0640 or 0600"; return 1 ;; esac
  fi
  [ -n "${HAVE_DATA:-}" ] || { refuse bad_args "file.write needs the content as data"; return 1; }
  [ ! -e "$dest" ] || [ -f "$dest" ] || { refuse not_a_file "$rel exists and is not a regular file"; return 1; }
  decode_data "$WORK/file.new" || return 1
  (umask 022; mkdir -p -- "$dir") || { failed io_error "could not create the directory"; return 1; }
  no_symlink_path "$MANAGED" "$rel" || { refuse symlink_in_path "a component of the path is a symlink"; return 1; }
  install -m "$perm" "$WORK/file.new" "$dir/.synus-broker.tmp" && mv -f -- "$dir/.synus-broker.tmp" "$dest" ||
    { rm -f -- "$dir/.synus-broker.tmp"; failed io_error "could not write the file"; return 1; }
  R_EXIT=0
}

dispatch() { # dispatch <out>
  local out="$1"
  case "$VERB" in
    apt.install) verb_apt install "$out" ;;
    apt.remove)  verb_apt remove "$out" ;;
    apt.update)  verb_apt update "$out" ;;
    systemctl.start|systemctl.stop|systemctl.restart|systemctl.enable|systemctl.status)
                 verb_systemctl "${VERB#systemctl.}" "$out" ;;
    nginx.site)  verb_nginx_site write "$out" ;;
    nginx.site_remove) verb_nginx_site remove "$out" ;;
    certbot.cert) verb_certbot "$out" ;;
    ufw.allow)   verb_ufw allow "$out" ;;
    ufw.deny)    verb_ufw deny "$out" ;;
    file.write)  verb_file write "$out" ;;
    file.remove) verb_file remove "$out" ;;
    *) refuse verb_not_allowed "verb is not allowed: $(clean "$VERB")" ;;
  esac
}

verb_known() {
  case "$1" in
    apt.install|apt.remove|apt.update|systemctl.start|systemctl.stop|systemctl.restart|systemctl.enable|systemctl.status|\
    nginx.site|nginx.site_remove|certbot.cert|ufw.allow|ufw.deny|file.write|file.remove) return 0 ;;
  esac
  return 1
}

# ---- request parsing and approval ----

# copy_from_client <src> <dest> <max bytes>: copy a file the client wrote, after checking it is a regular
# file owned by the client. The copy is root-owned, so the client can no longer change what is checked.
copy_from_client() {
  local src="$1" dest="$2" max="$3"
  [ -f "$src" ] && [ ! -L "$src" ] || return 1
  [ "$(stat -c %u -- "$src")" = "$CLIENT_UID" ] || return 2
  [ "$(stat -c %s -- "$src")" -le "$max" ] || return 3
  head -c "$((max + 1))" -- "$src" > "$dest"
  [ "$(stat -c %s -- "$dest")" -le "$max" ] || return 3
}

parse_request() { # parse_request <file> <id>: sets VERB ARGS DATA HAVE_DATA APPROVAL
  local f="$1" id="$2" line n=0 total last
  VERB=""; ARGS=(); DATA=""; HAVE_DATA=""; APPROVAL=""
  [ -s "$f" ] && [ -z "$(tail -c 1 -- "$f")" ] || { refuse bad_request "request must end with a newline"; return 1; }
  total="$(wc -l < "$f")"
  while IFS= read -r line; do
    n=$((n + 1))
    if [[ "$line" =~ [[:cntrl:]] ]]; then refuse bad_request "control character on line $n"; return 1; fi
    case "$n" in
      1) [ "$line" = "synus-broker-request v1" ] || { refuse bad_request "unknown request format"; return 1; }; continue ;;
      2) [ "$line" = "id=$id" ] || { refuse bad_request "id line does not match the file name"; return 1; }; continue ;;
      3) [[ "$line" == verb=* ]] || { refuse bad_request "line 3 must be verb="; return 1; }; VERB="${line#verb=}"; continue ;;
    esac
    if [ "$n" -eq "$total" ]; then
      [[ "$line" == approval=* ]] || { refuse approval_missing "request carries no approval id"; return 1; }
      APPROVAL="${line#approval=}"
      continue
    fi
    case "$line" in
      arg=*)
        [ -z "$HAVE_DATA" ] || { refuse bad_request "arg after data"; return 1; }
        ARGS+=("${line#arg=}")
        [ "${#ARGS[@]}" -le "$MAX_ARGS" ] || { refuse bad_args "more than $MAX_ARGS arguments"; return 1; } ;;
      data=*)
        [ -z "$HAVE_DATA" ] || { refuse bad_request "data appears twice"; return 1; }
        HAVE_DATA=1; DATA="${line#data=}"
        [[ "$DATA" =~ ^[A-Za-z0-9+/]*={0,2}$ ]] || { refuse bad_data "data is not base64"; return 1; } ;;
      approval=*) refuse bad_request "approval must be the last line"; return 1 ;;
      *) refuse bad_request "unknown line $n"; return 1 ;;
    esac
  done < "$f"
  [ "$n" -ge 4 ] || { refuse approval_missing "request carries no approval id"; return 1; }
  last="$(tail -n 1 -- "$f")"
  [[ "$last" == approval=* ]] || { refuse approval_missing "request carries no approval id"; return 1; }
}

# check_approval <request copy> <id>: the grant exists, matches this exact request, is fresh and unused.
check_approval() {
  local req="$1" id="$2" digest now rc=0
  local grant="$APR_DIR/$APPROVAL" copy="$WORK/$id.grant"
  local g_id="" g_sum="" g_exp="" g_ref="" line n=0
  [[ "$APPROVAL" =~ ^[A-Za-z0-9_-]{22,128}$ ]] || { refuse approval_invalid "malformed approval id"; return 1; }
  if [ -e "$USED/$APPROVAL" ]; then refuse approval_reused "approval was already used"; return 1; fi
  copy_from_client "$grant" "$copy" 4096 || rc=$?
  rm -f -- "$grant"
  case "$rc" in
    0) ;;
    2) refuse approval_invalid "approval grant is not owned by $CLIENT"; return 1 ;;
    *) refuse approval_missing "no approval grant for this request (the user must approve it in chat)"; return 1 ;;
  esac
  while IFS= read -r line; do
    n=$((n + 1))
    case "$n:$line" in
      "1:synus-broker-approval v1") ;;
      2:request_id=*) g_id="${line#request_id=}" ;;
      3:request_sha256=*) g_sum="${line#request_sha256=}" ;;
      4:expires=*) g_exp="${line#expires=}" ;;
      5:ref=*) g_ref="${line#ref=}" ;;
      *) refuse approval_invalid "malformed approval grant"; return 1 ;;
    esac
  done < "$copy"
  [ "$n" -eq 5 ] || { refuse approval_invalid "malformed approval grant"; return 1; }
  [[ "$g_ref" =~ ^[A-Za-z0-9._:-]{1,128}$ ]] || { refuse approval_invalid "grant has no chat approval reference"; return 1; }
  GRANT_REF="$g_ref"
  [ "$g_id" = "$id" ] || { refuse approval_mismatch "approval is for a different request"; return 1; }
  digest="$(sed '$d' -- "$req" | sha256sum | cut -c1-64)"
  [ "$g_sum" = "$digest" ] || { refuse approval_mismatch "request changed after it was approved"; return 1; }
  [[ "$g_exp" =~ ^[0-9]{1,12}$ ]] || { refuse approval_invalid "bad expiry"; return 1; }
  now="${SYNUS_BROKER_NOW:-$(date +%s)}"
  [ "$g_exp" -gt "$now" ] || { refuse approval_expired "approval expired"; return 1; }
  [ "$g_exp" -le "$((now + MAX_GRANT_TTL))" ] || { refuse approval_invalid "approval expiry is too far ahead"; return 1; }
  # Single use from here on, even if the verb fails.
  : > "$USED/$APPROVAL"
}

handle() { # handle <path in requests/>
  local path="$1" name id copy out rc=0
  name="$(basename -- "$path")"
  R_STATUS=""; R_CODE=""; R_MSG=""; R_EXIT=-1; GRANT_REF=""; VERB=""; APPROVAL=""; ARGS=()
  if ! [[ "$name" =~ ^[a-z0-9][a-z0-9-]{7,63}\.req$ ]]; then
    rm -rf -- "$path"
    log "id=- status=refused code=bad_name file=$(clean "$name")"
    return 0
  fi
  id="${name%.req}"
  copy="$WORK/$id.req"; out="$WORK/$id.log"
  rm -f -- "$copy" "$out"
  copy_from_client "$path" "$copy" "$MAX_REQ_BYTES" || rc=$?
  rm -rf -- "$path"
  : > "$out"
  case "$rc" in
    0)
      if parse_request "$copy" "$id"; then
        if ! verb_known "$VERB"; then
          refuse verb_not_allowed "verb is not allowed: $(clean "$VERB")" || true
        elif check_approval "$copy" "$id"; then
          if dispatch "$out"; then R_STATUS=ok; R_CODE=ok; [ -n "$R_MSG" ] || R_MSG="done"; fi
        fi
      fi ;;
    1) refuse not_regular "request is not a regular file" || true ;;
    2) refuse not_owner "request is not owned by $CLIENT" || true ;;
    *) refuse too_large "request is larger than $MAX_REQ_BYTES bytes" || true ;;
  esac
  [ -n "$R_STATUS" ] || failed internal "no result"  || true
  local args_txt=""
  if [ "${#ARGS[@]}" -gt 0 ]; then args_txt="$(clean "${ARGS[*]}")"; fi
  log "id=$id approval=$(clean "${APPROVAL:--}") ref=$(clean "${GRANT_REF:--}") verb=$(clean "${VERB:--}") args=[$args_txt] status=$R_STATUS code=$R_CODE exit=$R_EXIT"
  respond "$id" "$out"
  rm -f -- "$copy" "$out" "$WORK/$id.grant" "$WORK/site.new" "$WORK/site.norm" "$WORK/site.backup" "$WORK/file.new" "$WORK/unit.check"
}

main() {
  CLIENT_UID="$(id -u -- "$CLIENT")" || { log "client account $CLIENT does not exist"; exit 1; }
  CLIENT_GID="$(id -g -- "$CLIENT")"
  for d in "$SPOOL" "$REQ_DIR" "$APR_DIR" "$RES_DIR"; do
    [ -d "$d" ] && [ ! -L "$d" ] || { log "$d is missing or a symlink; refusing to run"; exit 1; }
  done
  [ ! -L "$STATE" ] || { log "$STATE is a symlink; refusing to run"; exit 1; }
  mkdir -p -- "$WORK" "$USED"
  chmod 0700 -- "$STATE" "$WORK" "$USED"
  exec 9> "$STATE/lock"
  flock -w 600 9 || { log "another broker run holds the lock"; exit 1; }

  local f processed=0
  # Keep going until the queue is empty, so requests that arrive mid-run are not left waiting.
  while :; do
    local found=0
    while IFS= read -r -d '' f; do
      found=1; processed=$((processed + 1))
      handle "$f"
    done < <(find "$REQ_DIR" -mindepth 1 -maxdepth 1 -print0 | sort -z)
    [ "$found" -eq 1 ] || break
    [ "$processed" -lt 1000 ] || { log "more than 1000 requests in one run; stopping"; break; }
  done

  # Housekeeping: stale grants, old results and old used ids.
  find "$APR_DIR" -mindepth 1 -maxdepth 1 -mmin +60 -exec rm -rf -- {} + 2>/dev/null || true
  find "$RES_DIR" -mindepth 1 -maxdepth 1 -type f -mtime +1 -delete 2>/dev/null || true
  find "$USED" -mindepth 1 -maxdepth 1 -type f -mtime +30 -delete 2>/dev/null || true
}

main "$@"
SYNUS_BROKER_EOF
  bash -n "$TMP/synus-broker" || fail broker_failed "the broker script failed its syntax check"
  install -m 0755 -o root -g root "$TMP/synus-broker" /usr/local/sbin/synus-broker

  cat > /etc/systemd/system/synus-broker.path <<'SYNUS_BROKER_EOF'
[Unit]
Description=Synus privileged request queue (requests the user approved in chat)

[Path]
DirectoryNotEmpty=/var/spool/synus-broker/requests
TriggerLimitIntervalSec=0
Unit=synus-broker.service

[Install]
WantedBy=multi-user.target
SYNUS_BROKER_EOF
  cat > /etc/systemd/system/synus-broker.service <<'SYNUS_BROKER_EOF'
[Unit]
Description=Run approved Synus privileged requests (apt, allowlisted systemctl, nginx, certbot, ufw, /etc/synus-managed)
StartLimitIntervalSec=0
Documentation=file:/usr/local/sbin/synus-broker

[Service]
Type=oneshot
# Runs as root on purpose: this is the one narrow root path. The script refuses every verb outside its
# allowlist and every request without a single-use approval grant from synus-link.
ExecStart=/usr/local/sbin/synus-broker
TimeoutStartSec=50min
SyslogIdentifier=synus-broker
StandardOutput=journal
StandardError=journal
UMask=0077
PrivateTmp=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectClock=true
ProtectHostname=true
# The agent's home and the link's state are never touched by any verb.
InaccessiblePaths=-/home/synus -/var/lib/synus-link
SYNUS_BROKER_EOF
  chmod 644 /etc/systemd/system/synus-broker.path /etc/systemd/system/synus-broker.service
  # start_services reloads systemd later; the path unit has to be known now so it is watching the queue
  # before the first agent run.
  systemctl daemon-reload
  systemctl enable --now synus-broker.path >/dev/null || fail broker_failed "could not start synus-broker.path"
}
# --- end broker (U21) ---

# --- Private Vault daemon (synus-vaultd) ---
# Own account (${VAULT_USER}), state in ${VAULT_STATE} (0700), unix socket ${VAULT_SOCK_DIR}/vault.sock (0660, group
# ${VAULT_GROUP}: the agent and the link). The daemon holds its own X25519 key and the item keys the user's browser
# granted to this server; the agent never sees values (fill, http and exec_env act inside the daemon / the approved CLI).
install_vault() {
  STEP_CODE="vault_failed"
  log "installing the Private Vault daemon (synus-vaultd)"
  # Parent of the socket: root-owned and group-writable by ${VAULT_USER} only (it creates the socket here); anyone can
  # traverse it, the socket itself is what is access controlled.
  install -d -m 0755 /etc/tmpfiles.d
  cat > /etc/tmpfiles.d/synus-vault.conf <<EOF
d ${VAULT_SOCK_DIR} 0775 root ${VAULT_USER} -
EOF
  systemd-tmpfiles --create /etc/tmpfiles.d/synus-vault.conf
  [ ! -L "$VAULT_SOCK_DIR" ] || die "refusing to use ${VAULT_SOCK_DIR}: it is a symlink"
  chown root:"$VAULT_USER" "$VAULT_SOCK_DIR"
  chmod 0775 "$VAULT_SOCK_DIR"

  install -d -m 0755 -o root -g root "$ETC_DIR"
  printf '{"agent_uid":%s,"link_uid":%s,"cdp_ports":[9222,0],"socket_group":"%s"%s}\n' \
    "$(id -u "$SYNUS_USER")" "$(id -u "$LINK_USER")" "$VAULT_GROUP" "${VAULT_FP:+,\"vault_fp\":\"$VAULT_FP\"}" > "${ETC_DIR}/vaultd.json.new"
  chown root:root "${ETC_DIR}/vaultd.json.new"
  chmod 0644 "${ETC_DIR}/vaultd.json.new"
  mv -f "${ETC_DIR}/vaultd.json.new" "${ETC_DIR}/vaultd.json"

  cat > /etc/systemd/system/synus-vaultd.service <<EOF
[Unit]
# Bursts or crash loops must never disable this unit for good (seen on a real VPS).
StartLimitIntervalSec=0
Description=Synus Private Vault daemon
After=local-fs.target
ConditionPathExists=${ETC_DIR}/vaultd.json

[Service]
Type=simple
User=${VAULT_USER}
Group=${VAULT_USER}
# Needed to chown the socket to ${VAULT_GROUP}; not a login group of this account.
SupplementaryGroups=${VAULT_GROUP}
WorkingDirectory=${VAULT_STATE}
Environment=HOME=${VAULT_STATE}
ExecStart=/usr/local/bin/synus-vaultd run --config ${ETC_DIR}/vaultd.json
Restart=on-failure
RestartSec=2
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=${VAULT_STATE} ${VAULT_SOCK_DIR}
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
# The http op needs egress (the SSRF guard is in the daemon), CDP is loopback.
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@mount @swap @reboot @module @raw-io @clock @debug @obsolete
SystemCallErrorNumber=EPERM
# No capabilities at all. exec_run trusts SO_PEERCRED uid plus a single-use approval token bound to the exact command
# (the old /proc/<pid>/exe check needed CAP_SYS_PTRACE and was dropped). Approved commands are NOT started from this
# sandbox: vaultd hands them to synus-vault-exec@.service (socket activation, below), which runs as ${SYNUS_USER}.
CapabilityBoundingSet=
AmbientCapabilities=

[Install]
WantedBy=multi-user.target
EOF

  # Where approved commands run (PVAULT-NODE 3.3). Only synus-vaultd (user ${VAULT_USER}) and root can connect: the socket
  # is root:${VAULT_USER} 0660 and ${SYNUS_USER} is not in that group. Each connection starts one exec-child as
  # ${SYNUS_USER}, with the agent's kind of sandbox (it must reach /home/${SYNUS_USER}), not vaultd's.
  cat > /etc/systemd/system/synus-vault-exec.socket <<EOF
[Unit]
Description=Synus Private Vault: socket for approved commands
After=synus-vaultd.service

[Socket]
ListenStream=${VAULT_SOCK_DIR}/vault-exec.sock
SocketUser=root
SocketGroup=${VAULT_USER}
SocketMode=0660
Accept=yes
MaxConnections=8

[Install]
WantedBy=sockets.target
EOF
  cat > /etc/systemd/system/synus-vault-exec@.service <<EOF
[Unit]
Description=Synus Private Vault: run one approved command (%i)
After=synus-vaultd.service

[Service]
User=${SYNUS_USER}
Group=${SYNUS_USER}
StandardInput=socket
StandardOutput=socket
StandardError=journal
ExecStart=/usr/local/bin/synus-vaultd exec-child
# One command, at most 5 minutes, and everything it started goes with it.
RuntimeMaxSec=300
KillMode=control-group
UMask=0007
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
InaccessiblePaths=-${LINK_STATE} -${SPOOL} -${PROXY_ENV} -${INSTALL_LOG} -${VAULT_STATE}
EOF
  systemctl daemon-reload
}
# --- end Private Vault daemon ---

# --- Vault browser (synus-vault-browser) ---
# Logins are typed into the vault's OWN headless Chromium, never into the agent's browser (which the agent controls and
# could read back). It runs as its own account ${VAULT_BROWSER_USER} (not the agent, not ${VAULT_USER}), with
# --remote-debugging-pipe (there is no TCP debugging port) and a fresh profile under ${VAULT_BROWSER_STATE} (0700) per
# login. systemd socket activation starts one `synus-vaultd browser-child` per connection to
# ${VAULT_SOCK_DIR}/vault-browser.sock (root:${VAULT_USER} 0660: only vaultd and root can connect), like synus-vault-exec.

# The Chromium the agent already installed (Playwright cache), newest first, or "" when there is none.
find_agent_chromium() {
  local d c best=""
  for d in "${PLAYWRIGHT_BROWSERS_PATH:-}" /opt/playwright "${SYNUS_HOME_DIR}/.cache/ms-playwright" "${SYNUS_HOME}/.cache/ms-playwright"; do
    [ -n "$d" ] && [ -d "$d" ] && [ ! -L "$d" ] || continue
    for c in "$d"/chromium-*/chrome-linux/chrome "$d"/chromium-*/chrome-linux64/chrome \
             "$d"/chromium_headless_shell-*/chrome-linux/headless_shell "$d"/chromium_headless_shell-*/chrome-headless-shell-linux64/chrome-headless-shell; do
      if [ -f "$c" ] && [ -x "$c" ] && [ ! -L "$c" ]; then best="$c"; fi
    done
    [ -z "$best" ] || break
  done
  printf '%s' "$best"
}

# fetch_vault_chromium: give the vault its own browser when the server has none. amd64: Google's
# "Chrome for Testing" headless shell at a PINNED version, checked against a PINNED sha256 (both
# below; bump them together). arm64: Debian's signed `chromium` package (Google publishes no arm64
# build; on Ubuntu `chromium` is a snap, which cannot run in this sandbox). Prints the binary path.
# Never fails the install: on any problem it warns and prints nothing.
VAULT_CHROMIUM_VERSION="158.0.8127.36"
VAULT_CHROMIUM_SHA256="2d3a23017323c54fd457a678e4351f895c4076d8050e39d5aa6247f93448b73a"
# cached_vault_chromium: prints the previously fetched browser when it is the pinned version (repairs must not re-download).
cached_vault_chromium() {
  local b="${VAULT_BROWSER_DIR}/chromium/chrome-headless-shell"
  [ -f "$b" ] && [ -x "$b" ] && [ ! -L "$b" ] && [ ! -L "$VAULT_BROWSER_DIR" ] || return 1
  [ -f "${VAULT_BROWSER_DIR}/.version" ] && [ "$(cat "${VAULT_BROWSER_DIR}/.version" 2>/dev/null)" = "$VAULT_CHROMIUM_VERSION" ] || return 1
  printf '%s' "$b"
}
fetch_vault_chromium() {
  local zip out
  if out="$(cached_vault_chromium)"; then printf '%s' "$out"; return 0; fi
  if [ "$ARCH" != amd64 ]; then
    if [ "$OS_ID" = debian ] && [ -n "$(pick_pkg chromium)" ]; then
      install_browser_deps soft >&2 || true
      with_heartbeat "installing chromium for the vault" apt_get install -y --no-install-recommends chromium >&2 &&
        [ -x /usr/bin/chromium ] && { printf '%s' /usr/bin/chromium; return 0; }
    fi
    warn "no Chromium build for ${ARCH} on ${OS_ID}: vault logins stay off on this server" >&2
    return 1
  fi
  install_browser_deps soft >&2 || { warn "browser libraries could not be installed: vault logins stay off" >&2; return 1; }
  if ! command -v unzip >/dev/null 2>&1; then
    apt_get install -y --no-install-recommends unzip >&2 || { warn "unzip is missing: vault logins stay off" >&2; return 1; }
  fi
  zip="$TMP/vault-chromium.zip"
  log "downloading Chromium ${VAULT_CHROMIUM_VERSION} for the vault (about 130 MB)" >&2
  if ! with_heartbeat "downloading Chromium" curl -fsSL --proto '=https' --tlsv1.2 --retry 3 -m 900 -o "$zip" \
    "https://storage.googleapis.com/chrome-for-testing-public/${VAULT_CHROMIUM_VERSION}/linux64/chrome-headless-shell-linux64.zip" >&2; then
    warn "could not download Chromium: vault logins stay off until the installer is re-run" >&2
    return 1
  fi
  if [ "$(sha256sum "$zip" | awk '{print $1}')" != "$VAULT_CHROMIUM_SHA256" ]; then
    rm -f "$zip"
    warn "the Chromium download did not match its pinned sha256: not installed" >&2
    return 1
  fi
  if [ -L "$VAULT_BROWSER_DIR" ] || [ -L "${VAULT_BROWSER_DIR}.new" ] || [ -L "${VAULT_BROWSER_DIR}.old" ]; then
    warn "${VAULT_BROWSER_DIR} (or its .new/.old) is a symlink: not installing the vault browser" >&2
    return 1
  fi
  rm -rf "${VAULT_BROWSER_DIR}.new"
  install -d -m 0755 -o root -g root "${VAULT_BROWSER_DIR}.new"
  if ! unzip -q "$zip" -d "${VAULT_BROWSER_DIR}.new" >&2 ||
    [ ! -f "${VAULT_BROWSER_DIR}.new/chrome-headless-shell-linux64/chrome-headless-shell" ]; then
    rm -rf "${VAULT_BROWSER_DIR}.new" "$zip"
    warn "could not unpack Chromium: vault logins stay off" >&2
    return 1
  fi
  rm -f "$zip"
  mv "${VAULT_BROWSER_DIR}.new/chrome-headless-shell-linux64" "${VAULT_BROWSER_DIR}.new/chromium"
  rm -rf "${VAULT_BROWSER_DIR}.old"
  if ! {
    chown -R root:root "${VAULT_BROWSER_DIR}.new" &&
    chmod -R go-w "${VAULT_BROWSER_DIR}.new" &&
    printf '%s
' "$VAULT_CHROMIUM_VERSION" > "${VAULT_BROWSER_DIR}.new/.version" &&
    chmod 0644 "${VAULT_BROWSER_DIR}.new/.version" &&
    { [ ! -e "$VAULT_BROWSER_DIR" ] || mv "$VAULT_BROWSER_DIR" "${VAULT_BROWSER_DIR}.old"; } &&
    { mv "${VAULT_BROWSER_DIR}.new" "$VAULT_BROWSER_DIR" || {
        [ ! -e "${VAULT_BROWSER_DIR}.old" ] || mv "${VAULT_BROWSER_DIR}.old" "$VAULT_BROWSER_DIR"; false; }; }
  }; then
    rm -rf "${VAULT_BROWSER_DIR}.new"
    if [ -e "${VAULT_BROWSER_DIR}.old" ] && [ ! -e "$VAULT_BROWSER_DIR" ]; then mv "${VAULT_BROWSER_DIR}.old" "$VAULT_BROWSER_DIR" || true; fi
    warn "could not put the vault browser in place: vault logins stay off" >&2
    return 1
  fi
  rm -rf "${VAULT_BROWSER_DIR}.old"
  out="${VAULT_BROWSER_DIR}/chromium/chrome-headless-shell"
  printf '%s' "$out"
}

# allow_browser_userns: Ubuntu 23.10+ blocks unprivileged user namespaces through AppArmor, which
# Chromium's sandbox needs. Give this one binary a profile that allows them (what Ubuntu itself ships
# for Chrome), instead of turning the browser sandbox off.
allow_browser_userns() {
  local bin="$1" f=/etc/apparmor.d/synus-vault-browser existed=0
  [ ! -e "$f" ] || existed=1
  [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null)" = 1 ] || return 0
  command -v apparmor_parser >/dev/null 2>&1 || return 0
  [ -d /etc/apparmor.d ] || return 0
  cat > "$f" <<EOF
# Managed by the Synus installer: lets the vault's own browser use its sandbox (user namespaces).
abi <abi/4.0>,
include <tunables/global>

profile synus-vault-browser ${bin} flags=(unconfined) {
  userns,
  include if exists <local/synus-vault-browser>
}
EOF
  chmod 0644 "$f"
  apparmor_parser -r "$f" >/dev/null 2>&1 || { [ "$existed" -eq 1 ] || rm -f "$f"; warn "could not load the AppArmor profile for the vault browser"; }
}

install_vault_browser() {
  STEP_CODE="vault_browser_failed"
  log "setting up the vault's own browser (${VAULT_BROWSER_USER})"
  local bin="" src="" c
  # A browser this installer already fetched at the pinned version is reused as is (no 130 MB re-download on repair).
  bin="$(cached_vault_chromium)" || bin=""
  [ -n "$bin" ] || src="$(find_agent_chromium)"
  if [ -n "$src" ]; then
    # The agent can write its own copy, and this browser runs as another account: run a root-owned COPY, never the agent's files.
    no_symlink "$VAULT_BROWSER_DIR" "${VAULT_BROWSER_DIR}.new"
    rm -rf "${VAULT_BROWSER_DIR}.new"
    install -d -m 0755 -o root -g root "${VAULT_BROWSER_DIR}.new"
    if cp -a "$(dirname "$src")" "${VAULT_BROWSER_DIR}.new/chromium" 2>/dev/null; then
      chown -R root:root "${VAULT_BROWSER_DIR}.new"
      chmod -R go-w "${VAULT_BROWSER_DIR}.new"
      rm -rf "$VAULT_BROWSER_DIR"
      mv -f "${VAULT_BROWSER_DIR}.new" "$VAULT_BROWSER_DIR"
      bin="${VAULT_BROWSER_DIR}/chromium/$(basename "$src")"
    else
      rm -rf "${VAULT_BROWSER_DIR}.new"
      warn "could not copy the agent's Chromium; trying a system Chromium"
    fi
  fi
  if [ -z "$bin" ]; then
    for c in /usr/bin/chromium /usr/bin/chromium-browser /usr/bin/google-chrome-stable /usr/bin/google-chrome; do
      if [ -x "$c" ]; then bin="$c"; break; fi
    done
  fi
  if [ -z "$bin" ] && [ "$VAULT_BROWSER_INSTALL" -eq 1 ]; then
    bin="$(fetch_vault_chromium)" || bin=""
  fi
  if [ -z "$bin" ]; then
    warn "no Chromium found (the agent has not installed one and there is no system package): the vault cannot log in to sites on this server until one is installed; then re-run the installer"
  else
    allow_browser_userns "$bin"
  fi

  install -d -m 0755 -o root -g root /etc/systemd/system
  cat > /etc/systemd/system/synus-vault-browser.socket <<EOF
[Unit]
Description=Synus Private Vault: socket for the vault's own browser
After=synus-vaultd.service

[Socket]
ListenStream=${VAULT_SOCK_DIR}/vault-browser.sock
SocketUser=root
SocketGroup=${VAULT_USER}
SocketMode=0660
Accept=yes
MaxConnections=2

[Install]
WantedBy=sockets.target
EOF
  # Chromium needs its own sandbox (user namespaces), JIT (no MemoryDenyWriteExecute) and egress; everything else is closed.
  cat > /etc/systemd/system/synus-vault-browser@.service <<EOF
[Unit]
Description=Synus Private Vault: one browser login (%i)
After=synus-vaultd.service

[Service]
User=${VAULT_BROWSER_USER}
Group=${VAULT_BROWSER_USER}
StandardInput=socket
StandardOutput=socket
StandardError=journal
Environment=HOME=${VAULT_BROWSER_STATE}
Environment=SYNUS_VAULT_BROWSER_DIR=${VAULT_BROWSER_STATE}
${bin:+Environment=SYNUS_VAULT_BROWSER_BIN=${bin}}
ExecStart=/usr/local/bin/synus-vaultd browser-child
# One login, at most 3 minutes, and the browser goes with it.
RuntimeMaxSec=180
KillMode=control-group
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=${VAULT_BROWSER_STATE}
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
ProtectHostname=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
RestrictRealtime=true
LockPersonality=true
CapabilityBoundingSet=
AmbientCapabilities=
IPAddressDeny=169.254.169.254
InaccessiblePaths=-${LINK_STATE} -${SPOOL} -${PROXY_ENV} -${INSTALL_LOG} -${VAULT_STATE} -${SYNUS_HOME_DIR}
EOF
  systemctl daemon-reload
}
# --- end Vault browser ---

# Start the vault before the agent and the link so both find the socket; move legacy logins (env.json) into it.
start_vaultd() {
  STEP_CODE="vaultd_failed"
  # The agent account must not be able to reach the exec socket (root:${VAULT_USER} 0660), or it could ask for any command.
  if id -nG "$SYNUS_USER" | tr ' ' '\n' | grep -qx "$VAULT_USER"; then
    gpasswd -d "$SYNUS_USER" "$VAULT_USER" >/dev/null 2>&1 || true
    if id -nG "$SYNUS_USER" | tr ' ' '\n' | grep -qx "$VAULT_USER"; then
      fail vaultd_failed "${SYNUS_USER} is in the ${VAULT_USER} group, which guards the approved-command socket"
    fi
  fi
  systemctl enable synus-vaultd.service >/dev/null
  systemctl restart synus-vaultd.service
  local i ok=0
  for i in $(seq 1 20); do
    if [ -S "${VAULT_SOCK_DIR}/vault.sock" ]; then ok=1; break; fi
    sleep 1
  done
  if [ "$ok" -ne 1 ]; then
    journalctl -u synus-vaultd.service -n 30 --no-pager >&2 || true
    # Degrade to a server without a Private Vault (hosts that cannot grant the unit its sandbox or capability):
    # without the config the link, secrets CLI and vault code keep the pre-vault behaviour.
    warn "synus-vaultd did not create ${VAULT_SOCK_DIR}/vault.sock within 20 s; continuing WITHOUT the Private Vault (see: journalctl -u synus-vaultd)"
    systemctl disable --now synus-vaultd.service synus-vault-exec.socket synus-vault-browser.socket >/dev/null 2>&1 || true
    rm -f "${ETC_DIR}/vaultd.json"
    return 0
  fi
  systemctl enable synus-vault-exec.socket >/dev/null
  systemctl restart synus-vault-exec.socket ||
    warn "synus-vault-exec.socket did not start: commands run with a vault secret (synus-secrets run) will fail until it does"
  systemctl enable synus-vault-browser.socket >/dev/null
  systemctl restart synus-vault-browser.socket ||
    warn "synus-vault-browser.socket did not start: the vault cannot log in to sites (login op) until it does"
  if [ -f "${SYNUS_HOME}/secrets/env.json" ] && [ ! -L "${SYNUS_HOME}/secrets/env.json" ]; then
    log "moving saved logins from ${SYNUS_HOME}/secrets/env.json into the vault"
    /usr/local/bin/synus-vaultd migrate-env --file "${SYNUS_HOME}/secrets/env.json" ||
      fail vaultd_failed "could not move the saved logins into the vault; env.json was left in place"
  fi
  log "synus-vaultd is running ($(/usr/local/bin/synus-vaultd version))"
}

# agent_wait_healthy: 0 once the (just restarted) agent answers /health and, when the installed synus-link
# has the deeper check (`synus-link agent-smoke`: /health/detailed, toolsets, ...), passes that too.
agent_wait_healthy() {
  log "waiting for the agent to answer on 127.0.0.1:${AGENT_PORT}"
  local healthy=0 i
  for i in $(seq 1 60); do
    if curl -fsS --proto '=http' --max-time 3 "http://127.0.0.1:${AGENT_PORT}/health" >/dev/null 2>&1; then healthy=1; break; fi
    [ $((i % 15)) -ne 0 ] || log "still waiting for the agent ($((i * 2))s)"
    sleep 2
  done
  [ "$healthy" -eq 1 ] || return 1
  # Older synus-link builds have no agent-smoke: /health is the whole check then.
  if ! { /usr/local/bin/synus-link help 2>&1 || true; } | grep -q 'agent-smoke'; then return 0; fi
  log "running the agent smoke check (synus-link agent-smoke)"
  local rc
  for i in 1 2 3; do
    rc=0
    # SYNUS_AGENT_URL (as in the synus-link unit): the link user cannot read the agent's .env for the port.
    as_link env "SYNUS_AGENT_URL=http://127.0.0.1:${AGENT_PORT}" timeout 180 /usr/local/bin/synus-link agent-smoke --wait 60s > "$TMP/smoke.out" 2>&1 || rc=$?
    redact < "$TMP/smoke.out" | tail -n 20 | sed 's/^/[synus-install] smoke: /'
    [ "$rc" -ne 0 ] || return 0
    [ "$i" -eq 3 ] || sleep 5
  done
  warn "the agent smoke check failed (exit ${rc})"
  return 1
}

# agent_point_current <version>: atomically point ${SYNUS_HOME}/current at versions/<version> (as the agent user).
agent_point_current() {
  as_synus sh -c 'cd "$1" && ln -sfn "versions/$2" current.rollback && mv -Tf current.rollback current' _ "$SYNUS_HOME" "$1"
}

# agent_rollback: point `current` back at the version that ran before this install, restart the agent and
# check it. On success the link records the new version as failed (release.json failed_agent: it reports
# previously_failed and does not retry it until the hub announces another one) and AGENT_VERSION is the
# old one. On failure the new version is put back (as before this change) and 1 is returned.
agent_rollback() {
  local new="$BUNDLE_VERSION" prev="$PREV_AGENT_VERSION"
  safe_version "$prev" && safe_version "$new" && [ "$prev" != "$new" ] || return 1
  as_synus test -x "${SYNUS_HOME}/versions/${prev}/.venv/bin/synus" || {
    warn "cannot roll back: agent ${prev} is no longer installed"
    return 1
  }
  warn "agent ${new} is unhealthy; rolling back to ${prev}"
  agent_point_current "$prev" || { warn "could not switch ${SYNUS_HOME}/current back to ${prev}"; return 1; }
  systemctl restart synus-agent.service || true
  if agent_wait_healthy; then
    AGENT_VERSION="$prev"
    as_link /usr/local/bin/synus-link set-local --agent-version "$prev" ||
      warn "could not record agent version ${prev} for synus-link"
    as_link sh -c 'f="$1/release.json"; t="$f.rollback"
      { if [ -s "$f" ]; then cat "$f"; else echo "{}"; fi; } | jq -c --arg v "$2" ".failed_agent = \$v" > "$t" &&
        chmod 600 "$t" && mv -f "$t" "$f"' _ "$LINK_STATE" "$new" ||
      warn "could not record the failed agent version ${new} for synus-link"
    log "rolled back to agent ${prev}; ${new} is marked failed and will not be retried until the hub offers another version"
    return 0
  fi
  journalctl -u synus-agent.service -n 20 --no-pager >&2 || true
  warn "agent ${prev} is unhealthy too; keeping ${new}"
  agent_point_current "$new" || true
  systemctl restart synus-agent.service || true
  return 1
}

start_services() {
  STEP_CODE="start_failed"
  systemctl daemon-reload
  systemctl enable --now synus-apply.path synus-agent-restart.path synus-agent-stop.path synus-host-uninstall.path synus-link-swap.path synus-host-update.path >/dev/null
  systemctl enable synus-agent.service synus-link.service >/dev/null
  start_vaultd

  if [ "$AGENT_PROBLEM" != agent_missing ]; then
    systemctl restart synus-agent.service
    if ! agent_wait_healthy; then
      journalctl -u synus-agent.service -n 40 --no-pager >&2 || true
      if [ "$AGENT_NEW_INSTALL" -eq 1 ] && agent_rollback; then
        AGENT_PROBLEM="agent_install_failed"
        AGENT_PROBLEM_MSG="agent ${BUNDLE_VERSION} did not become healthy; rolled back to ${AGENT_VERSION}, which is running (see: journalctl -u synus-agent)"
      else
        AGENT_PROBLEM="agent_unhealthy"
        AGENT_PROBLEM_MSG="the agent did not become healthy (see: journalctl -u synus-agent); the link is started so the Synus app can repair it"
      fi
      warn "$AGENT_PROBLEM_MSG"
      printf '[synus-install] SYNUS_ERROR %s %s\n' "$AGENT_PROBLEM" "$AGENT_PROBLEM_MSG" >&2
    fi
  fi

  # The link always starts, even without a working agent: it is how the app reaches this server.
  STEP_CODE="link_not_connected"
  as_link rm -f "$LINK_STATE/ctl/link-ok"
  systemctl restart synus-link.service
  log "waiting for synus-link to connect to ${HUB_URL}"
  local connected=0 i
  for i in $(seq 1 90); do
    if [ -s "$LINK_STATE/ctl/link-ok" ]; then connected=1; break; fi
    [ $((i % 30)) -ne 0 ] || log "still waiting for the link to connect (${i}s)"
    sleep 1
  done
  if [ "$connected" -ne 1 ]; then
    journalctl -u synus-link.service -n 30 --no-pager >&2 || true
    fail link_not_connected "synus-link did not connect to ${HUB_URL} within 90 s (firewall or proxy? see: journalctl -u synus-link)"
  fi
  log "synus-link is connected"
}

finish() {
  local fp
  fp="$(as_link /usr/local/bin/synus-link pubkey --fingerprint)"
  CUR_PHASE="done"
  printf '[synus-install] SYNUS_PHASE %s\n' "$CUR_PHASE"
  report "$AGENT_PROBLEM" "$AGENT_PROBLEM_MSG"   # empty code = success
  if [ -n "$AGENT_PROBLEM" ]; then
    log "the server is connected, but the agent needs attention: ${AGENT_PROBLEM_MSG}"
  else
    log "done. Node is registered; synus-agent (${AGENT_VERSION}) and synus-link are running."
  fi
  log "status: synus status   logs: synus logs -f   uninstall: synus uninstall"
  cat <<EOF

  ==================================================================
    Node key fingerprint:

        ${fp}

    In the Synus app, confirm that this server shows exactly this
    fingerprint before you add keys or logins to it.
  ==================================================================

EOF
  if [ -n "$AGENT_PROBLEM" ]; then exit 3; fi
}

main() {
  trap on_exit EXIT
  trap 'on_err "$?" "$LINENO" "$BASH_COMMAND"' ERR
  parse_args "$@"
  # One host update or install at a time. synus-host-update holds this lock and starts us with SYNUS_AUTO_UPDATE=1.
  if [ "${SYNUS_AUTO_UPDATE:-0}" != 1 ]; then
    exec 9>/run/synus-host-update.lock
    flock -n 9 2>/dev/null || fail preflight_failed "another Synus install or host update is running; try again in a few minutes"
  fi
  preflight
  setup_swap
  setup_accounts
  check_registration
  install_deps
  install_link_binary
  fetch_bundle
  register_node
  install_agent
  install_privileges
  install_helpers
  install_units
  install_broker
  install_vault
  install_vault_browser
  start_services
  finish
}

# Everything runs from main so a truncated download cannot execute a partial script.
main "$@"
