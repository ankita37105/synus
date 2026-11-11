#!/usr/bin/env bash
# Build the Synus Agent install bundle: dist/synus-agent-<version>.tar.gz + .sha256
#
# <version> comes from the SYNUS_VERSION file (<upstream tag>-synus.<n>, e.g. v0.23.1-synus.1).
# The bundle is a SOURCE tree (upstream blocks wheels; installs are `uv pip install -e .`), minus
# everything an agent runtime does not need (tests, desktop/web/TUI apps, docs site, upstream
# installers and CI, Nous-branded art). LICENSE, NOTICE and overlay/ always ship.
#
# Usage: scripts/synus/build_bundle.sh [--out DIR]     (default DIR: <repo>/dist)
#        scripts/synus/build_bundle.sh --list          print the repo-relative paths that would ship, build nothing
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${SYNUS_DIST_DIR:-$ROOT/dist}"
LIST_ONLY=0
while [ $# -gt 0 ]; do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --list) LIST_ONLY=1; shift ;;
    -h|--help) sed -n '2,13p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

cd "$ROOT"
[ -f SYNUS_VERSION ] || { echo "SYNUS_VERSION missing" >&2; exit 1; }
VERSION="$(tr -d '[:space:]' < SYNUS_VERSION)"
if ! printf '%s' "$VERSION" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+-synus\.[0-9]+$'; then
  echo "SYNUS_VERSION must look like v0.23.1-synus.1 (got '$VERSION')" >&2; exit 1
fi

for required in LICENSE NOTICE synus_brand.py pyproject.toml overlay/SOUL.md overlay/SYNUS.md \
                overlay/config/config.yaml.tmpl scripts/synus/install_overlay.sh; do
  [ -e "$required" ] || { echo "required file missing: $required" >&2; exit 1; }
done
[ -s overlay/SOUL.md ] || { echo "overlay/SOUL.md is empty" >&2; exit 1; }

NAME="synus-agent-$VERSION"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT

# Paths (ERE, anchored at repo root) that never ship.
EXCLUDE='^(tests|tests-js|apps|website|contributors|evals|nix|docker|\.github|ui-tui|web|assets)/'
EXCLUDE+='|^scripts/'
KEEP='^scripts/(synus|whatsapp-bridge)/'
EXCLUDE+='|^(README[^/]*\.md|CONTRIBUTING[^/]*\.md|SECURITY[^/]*\.md|AGENTS\.md|SOUL\.md|Dockerfile|docker-compose[^/]*\.yml)$'
EXCLUDE+='|^(flake\.(nix|lock)|justfile|lefthook\.yml|ruff\.pre-commit\.toml|setup-hermes\.(sh|ps1)|activate(\.fish|\.ps1)?)$'
EXCLUDE+='|^(package\.json|pnpm-lock\.yaml|pnpm-workspace\.yaml|eslint\.config\.shared\.mjs)$'
EXCLUDE+='|^(skills/autonomous-ai-agents/hermes-agent|optional-skills/devops/hermes-s6-container-supervision|optional-skills/software-development/(hermes-agent-skill-authoring|inspecting-hermes-desktop-dom))/'
EXCLUDE+='|^dist/'
# Upstream-branded or dev-only content with no runtime role (nothing imports these; see SYNUS_CHANGES.md):
#   - plugins/hermes-achievements: dashboard-only plugin (the dashboard is off in a Synus build), carries
#     upstream art/branding; per-plugin tests/docs
#   - nested AGENTS.md contributor guides, repo-lint/editor/CI dotfiles
EXCLUDE+='|^plugins/(hermes-achievements)/'
EXCLUDE+='|^plugins/[^/]+/(tests|docs)/'
EXCLUDE+='|(^|/)AGENTS\.md$'
EXCLUDE+='|^\.(coderabbit\.yaml|hadolint\.yaml|mailmap|npmrc|nvmrc|envrc|prettierignore|prettierrc|bytecode-fingerprint)$'

# Tracked + untracked-but-not-ignored files: (everything minus EXCLUDE) plus KEEP re-inclusions.
git ls-files -z --cached --others --exclude-standard > "$STAGE/all.lst"
{ LC_ALL=C grep -zEv "$EXCLUDE" "$STAGE/all.lst" || true
  LC_ALL=C grep -zE "$KEEP" "$STAGE/all.lst" || true; } | LC_ALL=C sort -zu > "$STAGE/files.lst"

if [ "$LIST_ONLY" = 0 ]; then mkdir -p "$OUT"; fi
if [ "$LIST_ONLY" = 1 ]; then
  tr '\0' '\n' < "$STAGE/files.lst"
  exit 0
fi

# pyproject.toml declares readme = "README.md": ship a minimal one instead of the upstream README.
mkdir -p "$STAGE/readme/$NAME"
cat > "$STAGE/readme/$NAME/README.md" <<README
# Synus Agent

Agent runtime installed by Synus on your own server. Version ${VERSION}.

Derived from Hermes Agent by Nous Research (MIT). See LICENSE and NOTICE.
README

# Reproducible archive, written straight from the working tree in one pass (no staging copy: per-file
# copies are very slow on Windows/Git Bash). Sorted names, fixed mtime/owner, no gzip timestamp.
# --ignore-failed-read skips files that are tracked but deleted in the working tree.
TAR_ARGS=(--mtime='2000-01-01 00:00:00 UTC' --owner=0 --group=0 --numeric-owner)
tar "${TAR_ARGS[@]}" --null -T "$STAGE/files.lst" --ignore-failed-read --sort=name     --transform "s,^,$NAME/," -cf "$STAGE/bundle.tar" 2>/dev/null || true
tar "${TAR_ARGS[@]}" -C "$STAGE/readme" -rf "$STAGE/bundle.tar" "$NAME/README.md"

# Sanity checks on the archive contents.
tar -tf "$STAGE/bundle.tar" > "$STAGE/contents.lst"
for must in LICENSE NOTICE SYNUS_VERSION synus_brand.py overlay/SOUL.md overlay/SYNUS.md             overlay/config/config.yaml.tmpl scripts/synus/install_overlay.sh uv.lock; do
  grep -qx "$NAME/$must" "$STAGE/contents.lst" || { echo "bundle is missing $must" >&2; exit 1; }
done
tar -xOf "$STAGE/bundle.tar" "$NAME/LICENSE" | cmp -s - LICENSE || { echo "LICENSE was altered" >&2; exit 1; }
if [ -n "$(sort "$STAGE/contents.lst" | uniq -d | head -1)" ]; then echo "duplicate entries in bundle" >&2; exit 1; fi

ARCHIVE="$OUT/$NAME.tar.gz"
gzip -n -9 -c "$STAGE/bundle.tar" > "$ARCHIVE"

if command -v sha256sum >/dev/null 2>&1; then SHA="$(sha256sum "$ARCHIVE" | cut -d' ' -f1)"
else SHA="$(shasum -a 256 "$ARCHIVE" | cut -d' ' -f1)"; fi
printf '%s  %s
' "$SHA" "$NAME.tar.gz" > "$ARCHIVE.sha256"

echo "built $ARCHIVE"
echo "sha256 $SHA"
echo "files  $(wc -l < "$STAGE/contents.lst")"
