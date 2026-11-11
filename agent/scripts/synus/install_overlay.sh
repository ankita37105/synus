#!/usr/bin/env bash
# Install the Synus overlay into a Synus Agent home. Run on the VPS by the Synus installer AFTER the
# agent itself has been installed (uv/pip). Idempotent: safe to re-run on every bundle update.
#
#   - copies overlay/ to $SYNUS_HOME/overlay (SOUL.md.tmpl keeps the untouched persona template)
#   - renders overlay/SOUL.md to $SYNUS_HOME/SOUL.md, substituting {{AGENT_NAME}}; never leaves it empty
#   - installs SYNUS.md as $SYNUS_HOME/SYNUS.md (global context, loaded every session by the agent);
#     nothing is written into the workdir, and a stale $SYNUS_WORKDIR/.hermes.md that an earlier
#     version of this script created (byte-identical to the guide) is removed
#   - renders config.yaml from overlay/config/config.yaml.tmpl if absent; if present, only makes sure
#     skills.external_dirs lists $SYNUS_HOME/overlay/skills
#   - copies helper scripts (backup.sh, uptime_check.sh) to $SYNUS_WORKDIR/bin
#   - optionally upserts API server settings into $SYNUS_HOME/.env (only when SYNUS_API_SERVER_KEY is set)
#
# Environment (all optional):
#   SYNUS_HOME           agent home                         (default: $HOME/.synus)
#   SYNUS_WORKDIR        agent working directory            (default: $HOME/synus)
#   SYNUS_OVERLAY_DIR    overlay source                     (default: <this checkout>/overlay)
#   SYNUS_AGENT_NAME     persona name (default: the name recorded in $SYNUS_HOME/.agent_name, else Synus)
#   SYNUS_PROVIDER / SYNUS_MODEL / SYNUS_BASE_URL            config template values (default: empty)
#   SYNUS_APPROVAL_MODE  smart | manual | off               (default: smart)
#   SYNUS_API_SERVER_KEY if set: write API_SERVER_ENABLED/HOST/PORT/KEY to $SYNUS_HOME/.env (0600);
#                        host is always 127.0.0.1; SYNUS_API_SERVER_PORT overrides 8642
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
if [ ! -f "$CONFIG" ]; then
  render_yaml "$OVERLAY_SRC/config/config.yaml.tmpl" \
    "PROVIDER=$PROVIDER" "MODEL=$MODEL" "BASE_URL=$BASE_URL" \
    "SYNUS_HOME=$CFG_HOME" "SYNUS_WORKDIR=$CFG_WORKDIR" "APPROVAL_MODE=$APPROVAL_MODE" \
    | write_file "$CONFIG" 600
  # Comment lines in the template legitimately mention placeholders; only live YAML lines matter.
  if grep -v '^[[:space:]]*#' "$CONFIG" | grep -q '{{[A-Z_]*}}'; then
    rm -f "$CONFIG"; die "config template has unreplaced placeholders"
  fi
  say "config.yaml rendered from template"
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

# 6. API server settings (loopback only, key required). Only when the installer hands us a key.
if [ -n "${SYNUS_API_SERVER_KEY:-}" ]; then
  case "$SYNUS_API_SERVER_KEY" in *$'\n'*|*\"*|*\'*) die "SYNUS_API_SERVER_KEY has unsafe characters" ;; esac
  API_PORT="${SYNUS_API_SERVER_PORT:-8642}"
  case "$API_PORT" in ''|*[!0-9]*) die "SYNUS_API_SERVER_PORT must be numeric" ;; esac
  ENV_FILE="$SYNUS_HOME/.env"
  touch "$ENV_FILE"; chmod 600 "$ENV_FILE"
  upsert_env() { # name value
    local tmp; tmp="$(mktemp "$ENV_FILE.XXXXXX")"
    grep -v "^$1=" "$ENV_FILE" > "$tmp" || true
    printf '%s=%s\n' "$1" "$2" >> "$tmp"
    chmod 600 "$tmp"; mv -f "$tmp" "$ENV_FILE"
  }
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
