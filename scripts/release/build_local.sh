#!/usr/bin/env bash
# build_local.sh - build the node release the hub image builds (Dockerfile stages bundle, link,
# release), into a plain directory. No Docker needed. For testing and for inspecting what the
# image will serve. It does not publish anything.
#
# Usage: scripts/release/build_local.sh --out DIR
#
# Versions are content based (scripts/release/content_version.sh):
#   agent version = <agent/SYNUS_VERSION>+<content id of agent/>
#   link version  = <agent/SYNUS_VERSION>+<content id of link/>
# so a change outside agent/ and link/ (web panel, hub) gives no new node version, and a change to
# one of them updates only that component. SYNUS_AGENT_ID / SYNUS_LINK_ID override the ids.
#
# Output in DIR (the same files the image puts in /app/releases):
#   synus-agent-<AGENT_VERSION>.tar.gz   synus-link-linux-amd64   synus-link-linux-arm64
#   install.sh                           manifest.json
#
# Requires: bash, git, tar, gzip, coreutils, go (1.26+). The bundle is built from the working tree
# of agent/ (tracked and untracked-but-not-ignored files), the same set the image sees from a clean
# checkout, so use a clean checkout for a build you intend to compare with the image.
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

AGENT_DIR="$ROOT/agent"
LINK_DIR="$ROOT/link"
SYNUS_VER="$(tr -d '[:space:]' < "$AGENT_DIR/SYNUS_VERSION")"
[ -n "$SYNUS_VER" ] || die "agent/SYNUS_VERSION is empty"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

# 1. Agent bundle. build_bundle.sh names the tarball after SYNUS_VERSION alone; the image renames it
#    to carry "+<commit or sha>". Do the same here.
echo "build_local: building the agent bundle from $AGENT_DIR"
bash "$AGENT_DIR/scripts/synus/build_bundle.sh" --out "$TMP/raw" >/dev/null
RAW="$TMP/raw/synus-agent-${SYNUS_VER}.tar.gz"
[ -f "$RAW" ] || die "bundle was not written to $RAW"
SHA="$(sha256sum "$RAW" | cut -d' ' -f1)"
ID="$(printf '%s' "${SOURCE_COMMIT:-$SHA}" | cut -c1-12)"
VERSION="${SYNUS_VER}+${ID}"
mv "$RAW" "$OUT/synus-agent-${VERSION}.tar.gz"

# 2. synus-link, static, for both architectures. Same flags as the Dockerfile link stage.
(
  cd "$LINK_DIR"
  for arch in amd64 arm64; do
    echo "build_local: building synus-link linux/$arch ($VERSION)"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false \
      -ldflags "-s -w -X github.com/synus/link/internal/config.Version=${VERSION}" \
      -o "$OUT/synus-link-linux-$arch" ./cmd/synus-link
  done
)

# 3. Installer and manifest.
cp "$ROOT/deploy/node/install.sh" "$OUT/install.sh"
cp "$ROOT/deploy/node/uninstall.sh" "$OUT/uninstall.sh"   # the hub serves /uninstall.sh from its bundle dir
sh "$ROOT/scripts/release/write_manifest.sh" "$OUT" "$VERSION"

echo "build_local: done. Files in $OUT:"
ls -l "$OUT"
