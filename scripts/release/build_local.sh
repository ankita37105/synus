#!/usr/bin/env bash
# build_local.sh - build the node release the hub image builds (Dockerfile stages bundle, link,
# release), into a plain directory. No Docker needed. For testing and for inspecting what the
# image will serve. It does not publish anything.
#
# Usage: scripts/release/build_local.sh --out DIR
#
# Versions are content based, computed the same way as the Dockerfile:
#   agent version = <agent/SYNUS_VERSION>+<id>  id = agent/scripts/synus/build_bundle.sh --id, the
#                   content id of exactly the files that ship in the bundle (agent tests, docs and
#                   CI files are not shipped, so changing them gives no new agent version)
#   link version  = <link/internal/config Version>+<id>  id = scripts/release/content_version.sh link
# so a change outside the shipped agent files and link/ (web panel, hub) gives no new node version,
# and a change to one of them updates only that component. SYNUS_AGENT_ID / SYNUS_LINK_ID (12 hex)
# override the ids.
#
# Output in DIR (the same files the image puts in /app/releases):
#   synus-agent-<AGENT_VERSION>.tar.gz   synus-link-linux-amd64   synus-link-linux-arm64
#   install.sh   uninstall.sh            manifest.json
#
# Requires: bash, git, tar, gzip, coreutils, go (1.26+). The bundle is built from the working tree
# of agent/ (tracked and untracked-but-not-ignored files), the same set the image sees from a clean
# checkout, so use a clean checkout (and LF line endings) for a build you intend to compare with
# the image.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

OUT=""
while [ $# -gt 0 ]; do
  case "$1" in
    --out) OUT="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "build_local: unknown argument: $1" >&2; exit 2 ;;
  esac
done
[ -n "$OUT" ] || { echo "build_local: --out DIR is required" >&2; exit 2; }

die() { echo "build_local: $*" >&2; exit 1; }
for tool in go git tar gzip sha256sum; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool not found on PATH"
done
is_id() { printf '%s' "$1" | grep -Eqx '[0-9a-f]{12}'; }

AGENT_DIR="$ROOT/agent"
LINK_DIR="$ROOT/link"
SYNUS_VER="$(tr -d '[:space:]' < "$AGENT_DIR/SYNUS_VERSION")"
[ -n "$SYNUS_VER" ] || die "agent/SYNUS_VERSION is empty"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

# 1. Agent bundle. build_bundle.sh names the tarball after SYNUS_VERSION alone and prints the
#    content id of the shipped files; the image renames the tarball to carry "+<id>". Same here.
echo "build_local: building the agent bundle from $AGENT_DIR"
bash "$AGENT_DIR/scripts/synus/build_bundle.sh" --out "$TMP/raw" > "$TMP/bundle.log"
RAW="$TMP/raw/synus-agent-${SYNUS_VER}.tar.gz"
[ -f "$RAW" ] || die "bundle was not written to $RAW"
AGENT_ID="${SYNUS_AGENT_ID:-$(sed -n 's/^id  *//p' "$TMP/bundle.log" | tr -d '[:space:]')}"
is_id "$AGENT_ID" || die "bad agent content id '$AGENT_ID'"
VERSION="${SYNUS_VER}+${AGENT_ID}"
mv "$RAW" "$OUT/synus-agent-${VERSION}.tar.gz"

# 2. synus-link, static, for both architectures. Same flags and version as the Dockerfile link stage.
LINK_BASE="$(sed -n 's/^var Version = "\([^"]*\)".*/\1/p' "$LINK_DIR/internal/config/config.go" | head -n1)"
LINK_BASE="${LINK_BASE:-0.0.0}"
LINK_ID="${SYNUS_LINK_ID:-$(sh "$ROOT/scripts/release/content_version.sh" "$LINK_DIR")}"
is_id "$LINK_ID" || die "bad link content id '$LINK_ID'"
LINK_VERSION="${LINK_BASE}+${LINK_ID}"
(
  cd "$LINK_DIR"
  for arch in amd64 arm64; do
    echo "build_local: building synus-link linux/$arch ($LINK_VERSION)"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false \
      -ldflags "-s -w -X github.com/synus/link/internal/config.Version=${LINK_VERSION}" \
      -o "$OUT/synus-link-linux-$arch" ./cmd/synus-link
  done
)

# 3. Installer and manifest.
cp "$ROOT/deploy/node/install.sh" "$OUT/install.sh"
cp "$ROOT/deploy/node/uninstall.sh" "$OUT/uninstall.sh"   # the hub serves /uninstall.sh from its bundle dir
sh "$ROOT/scripts/release/write_manifest.sh" "$OUT" "$VERSION" "$LINK_VERSION"

echo "build_local: done (agent $VERSION, link $LINK_VERSION). Files in $OUT:"
ls -l "$OUT"
