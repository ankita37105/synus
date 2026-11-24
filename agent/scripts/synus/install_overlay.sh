#!/usr/bin/env bash
# Install the Synus overlay into a Synus Agent home. Run on the VPS by the Synus installer AFTER the
# agent itself has been installed (uv/pip). Idempotent: safe to re-run on every bundle update.
#
#   - copies overlay/ to $SYNUS_HOME/overlay (SOUL.md.tmpl keeps the untouched persona template)
#   - renders overlay/SOUL.md to $SYNUS_HOME/SOUL.md, substituting {{AGENT_NAME}}; never leaves it empty
#   - installs SYNUS.md as $SYNUS_HOME/SYNUS.md (global context, loaded every session by the agent);
#     nothing is written into the workdir, and a stale $SYNUS_WORKDIR/.hermes.md that an earlier
#     version of this script created (byte-identical to the guide) is removed
#   - renders config.yaml from overlay/config/config.yaml.tmpl if absent; if present, makes sure
#     skills.external_dirs lists $SYNUS_HOME/overlay/skills and ADDS keys that newer templates carry
#     and the file lacks (approvals.* such as cron_mode and timeout, the approvals.deny patterns,
#     clarify and synus_memory in platform_toolsets.api_server). Values the user already set are never changed.
#   - copies helper scripts (backup.sh, uptime_check.sh) to $SYNUS_WORKDIR/bin
#   - installs overlay CLIs (overlay/bin/*: synus-mission, synus-routine) to $SYNUS_WORKDIR/bin and ~/.local/bin
#   - installs overlay plugins (overlay/plugins/*: the `synus` memory provider) to $SYNUS_HOME/plugins/;
#     an existing config with no memory.provider gets memory.provider: synus
#   - seeds SYNUS_GATEWAY_PLATFORMS= (empty) in $SYNUS_HOME/.env if absent; upserts API server settings (only when SYNUS_API_SERVER_KEY is set)
#
# Environment (all optional):
#   SYNUS_HOME           agent home                         (default: $HOME/.synus)
#   SYNUS_WORKDIR        agent working directory            (default: $HOME/synus)
#   SYNUS_OVERLAY_DIR    overlay source                     (default: <this checkout>/overlay)
#   SYNUS_AGENT_NAME     persona name (default: the name recorded in $SYNUS_HOME/.agent_name, else Synus)
#   SYNUS_PROVIDER / SYNUS_MODEL / SYNUS_BASE_URL            config template values (default: empty)
#   SYNUS_APPROVAL_MODE  smart | manual | off               (default: smart)
#   SYNUS_APPROVAL_TIMEOUT seconds an approval card waits in chat (default 600)
#   SYNUS_API_SERVER_KEY if set: write API_SERVER_ENABLED/HOST/PORT/KEY to $SYNUS_HOME/.env (0600);
#                        host is always 127.0.0.1; SYNUS_API_SERVER_PORT overrides 8650
#   SYNUS_MAX_CONCURRENT_RUNS parallel agent runs when config.yaml has none (default: 4 per GB of memory,
#                        8..64; 24 when memory is unknown). An existing value is never changed.
#   SYNUS_PYTHON         python with ruamel.yaml or PyYAML, for editing an existing config.yaml
#                        (default: python3)
#   SYNUS_OWNER          user[:group] to chown the result to (when run as root)
set -euo pipefail
shopt -u patsub_replacement 2>/dev/null || true

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHECKOUT="$(cd "$SCRIPT_DIR/../.." && pwd)"

SYNUS_HOME="${SYNUS_HOME:-$HOME/.synus}"
SYNUS_WORKDIR="${SYNUS_WORKDIR:-$HOME/synus}"
OVERLAY_SRC="${SYNUS_OVERLAY_DIR:-$CHECKOUT/overlay}"
AGENT_NAME="${SYNUS_AGENT_NAME:-}"
# A rename survives re-runs: fall back to the name recorded by the previous run, then to "Synus".
if [ -z "$AGENT_NAME" ] && [ -s "$SYNUS_HOME/.agent_name" ]; then AGENT_NAME="$(head -n1 "$SYNUS_HOME/.agent_name")"; fi
AGENT_NAME="${AGENT_NAME:-Synus}"
PROVIDER="${SYNUS_PROVIDER:-}"
MODEL="${SYNUS_MODEL:-}"
BASE_URL="${SYNUS_BASE_URL:-}"
APPROVAL_MODE="${SYNUS_APPROVAL_MODE:-smart}"
APPROVAL_TIMEOUT="${SYNUS_APPROVAL_TIMEOUT:-600}"
PYTHON="${SYNUS_PYTHON:-python3}"

die() { echo "install_overlay: $*" >&2; exit 1; }
say() { echo "install_overlay: $*"; }

# Values land inside double-quoted YAML scalars or prose: refuse anything that could break out.
check_value() { # name value
  case "$2" in
    *$'\n'*|*$'\r'*|*\"*|*\\*) die "$1 must not contain quotes, backslashes or newlines" ;;
  esac
}
for pair in "SYNUS_HOME:$SYNUS_HOME" "SYNUS_WORKDIR:$SYNUS_WORKDIR" "AGENT_NAME:$AGENT_NAME" \
            "PROVIDER:$PROVIDER" "MODEL:$MODEL" "BASE_URL:$BASE_URL"; do
  check_value "${pair%%:*}" "${pair#*:}"
done
[ "${#AGENT_NAME}" -le 40 ] || die "SYNUS_AGENT_NAME is longer than 40 characters"
case "$APPROVAL_MODE" in smart|manual|off) ;; *) die "SYNUS_APPROVAL_MODE must be smart, manual or off" ;; esac
case "$APPROVAL_TIMEOUT" in ''|*[!0-9]*) die "SYNUS_APPROVAL_TIMEOUT must be a number of seconds" ;; esac
case "$SYNUS_HOME" in /*) ;; *) die "SYNUS_HOME must be an absolute path" ;; esac
case "$SYNUS_WORKDIR" in /*) ;; *) die "SYNUS_WORKDIR must be an absolute path" ;; esac

[ -s "$OVERLAY_SRC/SOUL.md" ] || die "overlay SOUL.md missing or empty: $OVERLAY_SRC/SOUL.md"
[ -s "$OVERLAY_SRC/SYNUS.md" ] || die "overlay SYNUS.md missing or empty: $OVERLAY_SRC/SYNUS.md"
[ -f "$OVERLAY_SRC/config/config.yaml.tmpl" ] || die "config template missing: $OVERLAY_SRC/config/config.yaml.tmpl"

# Paths written INTO config.yaml (and handed to a native python) must be what the agent reads. Under Git
# Bash (MINGW/MSYS, local testing only) /c/foo becomes C:/foo; on Linux/macOS this is the identity.
native_path() {
  case "$(uname -s 2>/dev/null)" in
    MINGW*|MSYS*) if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; return; fi ;;
  esac
  printf '%s' "$1"
}
CFG_HOME="$(native_path "$SYNUS_HOME")"
CFG_WORKDIR="$(native_path "$SYNUS_WORKDIR")"

# render <file> NAME=value ... : replace {{NAME}} placeholders, print the result (trailing newline kept)
render() {
  local file="$1"; shift
  local content; content="$(cat "$file"; printf x)"; content="${content%x}"
  local kv
  for kv in "$@"; do
    content="${content//\{\{${kv%%=*}\}\}/${kv#*=}}"
  done
  printf '%s' "$content"
}

# render_yaml <file> NAME=value ... : like render, but comment lines (first non-blank char is '#') are
# copied verbatim, so placeholders merely *described* in header comments are never substituted.
render_yaml() {
  local file="$1"; shift
  local line kv out="" nl=$'\n'
  while IFS= read -r line || [ -n "$line" ]; do
    if [[ "$line" =~ ^[[:space:]]*# ]]; then
      out+="$line$nl"
    else
      for kv in "$@"; do line="${line//\{\{${kv%%=*}\}\}/${kv#*=}}"; done
      out+="$line$nl"
    fi
  done < "$file"
  printf '%s' "$out"
}

# write_file <dest> <mode> : stdin -> dest atomically, keeping a .bak of a differing previous file
write_file() {
  local dest="$1" mode="$2" tmp
  tmp="$(mktemp "$dest.XXXXXX")"
  cat > "$tmp"
  chmod "$mode" "$tmp"
  if [ -f "$dest" ] && ! cmp -s "$tmp" "$dest"; then cp -p "$dest" "$dest.bak"; fi
  mv -f "$tmp" "$dest"
}

umask 077
mkdir -p "$SYNUS_HOME" "$SYNUS_WORKDIR" "$SYNUS_WORKDIR/bin" "$SYNUS_HOME/skills"
chmod 700 "$SYNUS_HOME"
chmod 755 "$SYNUS_WORKDIR" "$SYNUS_WORKDIR/bin"

# 1. overlay copy (replace wholesale so removed skills disappear on update)
OVERLAY_DST="$SYNUS_HOME/overlay"
mkdir -p "$OVERLAY_DST"
if [ "$(cd "$OVERLAY_SRC" && pwd -P)" != "$(cd "$OVERLAY_DST" && pwd -P)" ]; then
  STAGING="$(mktemp -d "$SYNUS_HOME/.overlay.XXXXXX")"
  cp -a "$OVERLAY_SRC/." "$STAGING/"
  rm -rf "$OVERLAY_DST"
  mv "$STAGING" "$OVERLAY_DST"
  chmod 755 "$OVERLAY_DST"
fi
cp -f "$OVERLAY_SRC/SOUL.md" "$OVERLAY_DST/SOUL.md.tmpl"
say "overlay -> $OVERLAY_DST"

# 2. SOUL.md (persona). Fail loudly rather than ever leave it empty: an empty SOUL.md falls back to
#    the generic identity path.
SOUL_RENDERED="$(render "$OVERLAY_SRC/SOUL.md" "AGENT_NAME=$AGENT_NAME")"
[ -n "$(printf '%s' "$SOUL_RENDERED" | tr -d '[:space:]')" ] || die "rendered SOUL.md is empty"
case "$SOUL_RENDERED" in *'{{'*'}}'*) die "SOUL.md still has unreplaced placeholders" ;; esac
printf '%s' "$SOUL_RENDERED" | write_file "$SYNUS_HOME/SOUL.md" 600
say "SOUL.md rendered for agent name '$AGENT_NAME'"
printf '%s
' "$AGENT_NAME" | write_file "$SYNUS_HOME/.agent_name" 600

# 3. SYNUS.md: global context file, read every session from $SYNUS_HOME (no workdir copy needed).
SYNUS_MD_RENDERED="$(render "$OVERLAY_SRC/SYNUS.md" "AGENT_NAME=$AGENT_NAME"; printf x)"; SYNUS_MD_RENDERED="${SYNUS_MD_RENDERED%x}"
printf '%s' "$SYNUS_MD_RENDERED" | write_file "$SYNUS_HOME/SYNUS.md" 644
say "SYNUS.md -> $SYNUS_HOME/SYNUS.md"
# Earlier versions also wrote <workdir>/.hermes.md. Remove it only when it is still our copy: either
# identical to the current guide, or to the previous one saved as SYNUS.md.bak. Never touch a user's own file.
STALE="$SYNUS_WORKDIR/.hermes.md"
if [ -f "$STALE" ]; then
  if printf '%s' "$SYNUS_MD_RENDERED" | cmp -s - "$STALE"      || { [ -f "$SYNUS_HOME/SYNUS.md.bak" ] && cmp -s "$SYNUS_HOME/SYNUS.md.bak" "$STALE"; }; then
    rm -f "$STALE" "$STALE.bak"
    say "removed stale $STALE (created by an earlier install)"
  else
    say "note: $STALE differs from the Synus guide, left in place (it is not needed any more)"
  fi
fi

# 4. config.yaml
CONFIG="$SYNUS_HOME/config.yaml"
# Parallel agent runs from memory: 4 per GB, 8..64 (template default 24 when memory is unknown).
# Runs past the cap are not lost: the agent answers 429 and synus-link queues them until a slot frees.
# SYNUS_MAX_CONCURRENT_RUNS (positive integer) overrides the sizing. Only used where config.yaml has no value.
MAX_RUNS=24
MAX_RUNS_WHY="default (memory unknown)"
MEM_KB="$(awk '/^MemTotal:/ {print $2; exit}' /proc/meminfo 2>/dev/null || true)"
case "$MEM_KB" in
  ''|*[!0-9]*) ;;
  *) MAX_RUNS=$(( (MEM_KB + 524288) / 1048576 * 4 ))
     [ "$MAX_RUNS" -ge 8 ] || MAX_RUNS=8
     [ "$MAX_RUNS" -le 64 ] || MAX_RUNS=64
     MAX_RUNS_WHY="sized from $(( (MEM_KB + 524288) / 1048576 )) GB memory (4 per GB, 8..64)" ;;
esac
case "${SYNUS_MAX_CONCURRENT_RUNS:-}" in
  '') ;;
  *[!0-9]*|0*) die "SYNUS_MAX_CONCURRENT_RUNS must be a positive integer (got '${SYNUS_MAX_CONCURRENT_RUNS}')" ;;
  *) MAX_RUNS="$SYNUS_MAX_CONCURRENT_RUNS"; MAX_RUNS_WHY="from SYNUS_MAX_CONCURRENT_RUNS" ;;
esac
set_max_runs() { sed "s/^    max_concurrent_runs: 24\$/    max_concurrent_runs: $MAX_RUNS/"; }
if [ ! -f "$CONFIG" ]; then
  render_yaml "$OVERLAY_SRC/config/config.yaml.tmpl" \
    "PROVIDER=$PROVIDER" "MODEL=$MODEL" "BASE_URL=$BASE_URL" \
    "SYNUS_HOME=$CFG_HOME" "SYNUS_WORKDIR=$CFG_WORKDIR" "APPROVAL_MODE=$APPROVAL_MODE" "APPROVAL_TIMEOUT=$APPROVAL_TIMEOUT" \
    | set_max_runs | write_file "$CONFIG" 600
  # Comment lines in the template legitimately mention placeholders; only live YAML lines matter.
  if grep -v '^[[:space:]]*#' "$CONFIG" | grep -q '{{[A-Z_]*}}'; then
    rm -f "$CONFIG"; die "config template has unreplaced placeholders"
  fi
  say "config.yaml rendered from template (max_concurrent_runs=$MAX_RUNS, $MAX_RUNS_WHY; more runs queue)"
else
  EXT_DIR="$CFG_HOME/overlay/skills"
  "$PYTHON" - "$CONFIG" "$EXT_DIR" <<'PY'
import sys

path, ext = sys.argv[1], sys.argv[2]
try:
    from ruamel.yaml import YAML

    yaml = YAML()
    yaml.preserve_quotes = True
    with open(path, encoding="utf-8") as fh:
        data = yaml.load(fh) or {}

    def dump(d):
        with open(path, "w", encoding="utf-8") as fh:
            yaml.dump(d, fh)

except ImportError:
    try:
        import yaml as pyyaml  # PyYAML fallback (drops comments)
    except ImportError:
        pyyaml = None
    if pyyaml is None:
        # No YAML library in this interpreter: minimal text edit, only when it is unambiguous.
        import re

        text = open(path, encoding="utf-8").read()
        if ext in text:
            print("install_overlay: skills.external_dirs already lists", ext)
        elif re.search(r"^\s*external_dirs\s*:", text, re.M):
            sys.exit("install_overlay: cannot edit skills.external_dirs without a YAML library; set SYNUS_PYTHON")
        elif re.search(r"^skills\s*:\s*$", text, re.M):
            text = re.sub(r"^skills\s*:\s*$", 'skills:\n  external_dirs:\n    - "%s"' % ext, text, count=1, flags=re.M)
            open(path, "w", encoding="utf-8").write(text)
            print("install_overlay: registered", ext, "in skills.external_dirs")
        else:
            with open(path, "a", encoding="utf-8") as fh:
                fh.write('\nskills:\n  external_dirs:\n    - "%s"\n' % ext)
            print("install_overlay: registered", ext, "in skills.external_dirs")
        sys.exit(0)

    with open(path, encoding="utf-8") as fh:
        data = pyyaml.safe_load(fh) or {}

    def dump(d):
        with open(path, "w", encoding="utf-8") as fh:
            pyyaml.safe_dump(d, fh, sort_keys=False)

skills = data.get("skills")
if not isinstance(skills, dict):
    skills = {}
    data["skills"] = skills
dirs = skills.get("external_dirs")
if not isinstance(dirs, list):
    dirs = []
if ext not in [str(d) for d in dirs]:
    dirs.append(ext)
    skills["external_dirs"] = dirs
    dump(data)
    print("install_overlay: registered", ext, "in skills.external_dirs")
else:
    print("install_overlay: skills.external_dirs already lists", ext)
PY
  # Newer defaults for an existing config (installs from before they existed): add what is missing.
  MERGE_TMPL="$(mktemp "$SYNUS_HOME/.config-tmpl.XXXXXX")"
  render_yaml "$OVERLAY_SRC/config/config.yaml.tmpl"     "PROVIDER=$PROVIDER" "MODEL=$MODEL" "BASE_URL=$BASE_URL"     "SYNUS_HOME=$CFG_HOME" "SYNUS_WORKDIR=$CFG_WORKDIR" "APPROVAL_MODE=$APPROVAL_MODE" "APPROVAL_TIMEOUT=$APPROVAL_TIMEOUT" | set_max_runs > "$MERGE_TMPL"
  "$PYTHON" - "$CONFIG" "$(native_path "$MERGE_TMPL")" <<'PY' || { rm -f "$MERGE_TMPL"; die "could not merge new defaults into $CONFIG"; }
import sys

path, tmpl_path = sys.argv[1], sys.argv[2]
try:
    from ruamel.yaml import YAML

    yaml = YAML()
    yaml.preserve_quotes = True
    load = yaml.load

    def dump(d):
        with open(path, "w", encoding="utf-8") as fh:
            yaml.dump(d, fh)
except ImportError:
    try:
        import yaml as pyyaml
    except ImportError:
        print("install_overlay: no YAML library; new approval defaults were not merged (set SYNUS_PYTHON)")
        sys.exit(0)
    load = pyyaml.safe_load

    def dump(d):
        with open(path, "w", encoding="utf-8") as fh:
            pyyaml.safe_dump(d, fh, sort_keys=False)

with open(path, encoding="utf-8") as fh:
    cfg = load(fh) or {}
with open(tmpl_path, encoding="utf-8") as fh:
    tmpl = load(fh) or {}

added = []


def section(parent, key):
    cur = parent.get(key)
    if cur is None:
        parent[key] = {}
        cur = parent[key]
    return cur if isinstance(cur, dict) else None


t_app = tmpl.get("approvals") or {}
app = section(cfg, "approvals")
if app is not None:
    for key, value in t_app.items():
        if key != "deny" and key not in app:
            app[key] = value
            added.append("approvals." + key)
    deny = app.get("deny")
    if deny is None:
        app["deny"] = deny = []
    if isinstance(deny, list):
        have = {str(x).lower() for x in deny}
        fresh = [p for p in t_app.get("deny") or [] if str(p).lower() not in have]
        deny.extend(fresh)
        if fresh:
            added.append("approvals.deny (+%d)" % len(fresh))

pt = section(cfg, "platform_toolsets")
if pt is not None:
    api = pt.get("api_server")
    if api is None:
        pt["api_server"] = list((tmpl.get("platform_toolsets") or {}).get("api_server") or ["hermes-api-server", "clarify", "synus_memory"])
        added.append("platform_toolsets.api_server")
    elif isinstance(api, list):
        # clarify (question cards) and synus_memory (shared memory + team notes) shipped after early
        # installs; append whichever is missing, keeping everything the user listed.
        for name in ("clarify", "synus_memory"):
            if name not in [str(x) for x in api]:
                api.append(name)
                added.append("platform_toolsets.api_server " + name)

# agent.*: add keys the template has and this config lacks (e.g. clarify_timeout); never change a value
# the user or an earlier version set.
t_agent = tmpl.get("agent") or {}
ag = section(cfg, "agent")
if ag is not None:
    for key, value in t_agent.items():
        if key not in ag:
            ag[key] = value
            added.append("agent." + key)

# compression.*: the safety-net cap (threshold_tokens) and its ratio. Added when missing; threshold_tokens
# also when null (the upstream "no cap" default a config writer may have copied in). A number already set is kept.
t_comp = tmpl.get("compression") or {}
comp = section(cfg, "compression") if t_comp else None
if comp is not None:
    for key, value in t_comp.items():
        if key not in comp or (key == "threshold_tokens" and comp.get(key) is None):
            comp[key] = value
            added.append("compression." + key)

# gateway.api_server.max_concurrent_runs (sized from memory): add when missing, never change a value already set.
t_runs = ((tmpl.get("gateway") or {}).get("api_server") or {}).get("max_concurrent_runs")
gw = section(cfg, "gateway") if t_runs is not None else None
gw_api = section(gw, "api_server") if gw is not None else None
if gw_api is not None and "max_concurrent_runs" not in gw_api:
    gw_api["max_concurrent_runs"] = t_runs
    added.append("gateway.api_server.max_concurrent_runs=%s" % t_runs)
elif gw_api is not None:
    print("install_overlay: keeping gateway.api_server.max_concurrent_runs=%s (already set; runs past it queue)" % gw_api["max_concurrent_runs"])

# delegation.*: add keys the template has and this config lacks (gateway_mode: inline, so subagent results
# come back inside the turn over the API server); never change a value already set.
t_del = tmpl.get("delegation") or {}
dl = section(cfg, "delegation")
if dl is not None:
    for key, value in t_del.items():
        if key not in dl:
            dl[key] = value
            added.append("delegation." + key)

# tools.tool_search.defer: rarely used tools stay out of every model call (prompt size). Only set when the
# config has no list of its own, so a user's choice to make a tool eager is kept.
t_defer = ((tmpl.get("tools") or {}).get("tool_search") or {}).get("defer")
if isinstance(t_defer, list):
    tools = section(cfg, "tools")
    ts = section(tools, "tool_search") if tools is not None else None
    if ts is not None and ts.get("defer") is None:
        ts["defer"] = list(t_defer)
        added.append("tools.tool_search.defer")
    # older templates deferred delegate_task, which forces every delegation onto the detached path (results
    # never reach the user over the API server). It must be eager: drop it from an existing list.
    if ts is not None and isinstance(ts.get("defer"), list) and "delegate_task" in ts["defer"]:
        ts["defer"] = [t for t in ts["defer"] if t != "delegate_task"]
        added.append("tools.tool_search.defer -delegate_task")

# memory.provider: synus (shared memory across servers) when the config names no provider; a provider the
# user picked is kept. memory.synus settings are added when missing.
t_mem = tmpl.get("memory") or {}
mem = section(cfg, "memory") if t_mem.get("provider") else None
if mem is not None:
    if not str(mem.get("provider") or "").strip():
        mem["provider"] = t_mem["provider"]
        added.append("memory.provider=%s" % t_mem["provider"])
    if isinstance(t_mem.get("synus"), dict) and "synus" not in mem:
        mem["synus"] = dict(t_mem["synus"])
        added.append("memory.synus")

if added:
    dump(cfg)
    print("install_overlay: config.yaml gained:", ", ".join(added))
else:
    print("install_overlay: config.yaml already has the current defaults")
PY
  rm -f "$MERGE_TMPL"
  chmod 600 "$CONFIG"
fi

# 5. helper scripts for the agent's workdir
for helper in devops/backups/scripts/backup.sh devops/monitoring/scripts/uptime_check.sh; do
  if [ -f "$OVERLAY_SRC/skills/$helper" ]; then
    install -m 0755 "$OVERLAY_SRC/skills/$helper" "$SYNUS_WORKDIR/bin/$(basename "$helper")"
  else
    say "warning: overlay helper missing: skills/$helper"
  fi
done

# 5b. overlay CLIs (overlay/bin/*, e.g. synus-mission): into $SYNUS_WORKDIR/bin and ~/.local/bin, which is on
#     the agent service's PATH (the Go CLIs such as synus-send-file are synus-link symlinks in /usr/local/bin).
if [ -d "$OVERLAY_SRC/bin" ]; then
  USER_BIN=""
  # Only for the real layout (agent home = ~/.synus, run as the agent user): as root $HOME is not the
  # agent's home, and a test install into a temp SYNUS_HOME must not touch the caller's ~/.local/bin.
  if [ "$(id -u)" != "0" ] && [ -n "${HOME:-}" ] && [ "$SYNUS_HOME" = "$HOME/.synus" ]; then
    USER_BIN="$HOME/.local/bin"
  fi
  [ -z "$USER_BIN" ] || mkdir -p "$USER_BIN"
  for cli in "$OVERLAY_SRC"/bin/*; do
    [ -f "$cli" ] || continue
    install -m 0755 "$cli" "$SYNUS_WORKDIR/bin/$(basename "$cli")"
    [ -z "$USER_BIN" ] || install -m 0755 "$cli" "$USER_BIN/$(basename "$cli")"
  done
  say "overlay CLIs -> $SYNUS_WORKDIR/bin${USER_BIN:+, $USER_BIN}"
fi
mkdir -p "$SYNUS_HOME/missions"; chmod 700 "$SYNUS_HOME/missions"
mkdir -p "$SYNUS_HOME/routines"; chmod 700 "$SYNUS_HOME/routines"

# 5c. overlay plugins (overlay/plugins/<name>/, e.g. the `synus` shared-memory provider): replaced wholesale in
#     $SYNUS_HOME/plugins/<name> (the agent's user plugin dir; upstream plugins/memory/ is closed to new providers).
if [ -d "$OVERLAY_SRC/plugins" ]; then
  mkdir -p "$SYNUS_HOME/plugins"
  for plugin in "$OVERLAY_SRC"/plugins/*/; do
    [ -f "$plugin/__init__.py" ] || continue
    name="$(basename "$plugin")"
    PSTAGE="$(mktemp -d "$SYNUS_HOME/plugins/.$name.XXXXXX")"
    cp -a "$plugin." "$PSTAGE/"
    rm -rf "$SYNUS_HOME/plugins/$name"
    mv "$PSTAGE" "$SYNUS_HOME/plugins/$name"
    chmod 755 "$SYNUS_HOME/plugins/$name"
    say "plugin $name -> $SYNUS_HOME/plugins/$name"
  done
fi

# 6. .env: messaging gateway stays off (G34), then API server settings (loopback only, key required)
ENV_FILE="$SYNUS_HOME/.env"
touch "$ENV_FILE"; chmod 600 "$ENV_FILE"
upsert_env() { # name value
  local tmp; tmp="$(mktemp "$ENV_FILE.XXXXXX")"
  grep -v "^$1=" "$ENV_FILE" > "$tmp" || true
  printf '%s=%s\n' "$1" "$2" >> "$tmp"
  chmod 600 "$tmp"; mv -f "$tmp" "$ENV_FILE"
}
# Seed empty (no platform allowed) only when absent: synus-link owns the value once the user configures a bot.
grep -q "^SYNUS_GATEWAY_PLATFORMS=" "$ENV_FILE" || upsert_env SYNUS_GATEWAY_PLATFORMS ""
if [ -n "${SYNUS_API_SERVER_KEY:-}" ]; then
  case "$SYNUS_API_SERVER_KEY" in *$'\n'*|*\"*|*\'*) die "SYNUS_API_SERVER_KEY has unsafe characters" ;; esac
  API_PORT="${SYNUS_API_SERVER_PORT:-8650}"
  case "$API_PORT" in ''|*[!0-9]*) die "SYNUS_API_SERVER_PORT must be numeric" ;; esac
  upsert_env API_SERVER_ENABLED true
  upsert_env API_SERVER_HOST 127.0.0.1
  upsert_env API_SERVER_PORT "$API_PORT"
  upsert_env API_SERVER_KEY "$SYNUS_API_SERVER_KEY"
  say "API server settings written to $ENV_FILE (127.0.0.1:$API_PORT, key not shown)"
fi

# 7. ownership
if [ -n "${SYNUS_OWNER:-}" ] && [ "$(id -u)" = "0" ]; then
  chown -R "$SYNUS_OWNER" "$SYNUS_HOME" "$SYNUS_WORKDIR"
fi

say "done (home=$SYNUS_HOME workdir=$SYNUS_WORKDIR)"
