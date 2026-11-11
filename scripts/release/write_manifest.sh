#!/bin/sh
# write_manifest.sh - write manifest.json for a release directory built by the hub Dockerfile
# (and by scripts/release/build_local.sh). Used by both, so the two cannot drift.
#
# Usage: sh scripts/release/write_manifest.sh DIR VERSION
#
# DIR must already contain:
#   synus-agent-VERSION.tar.gz
#   synus-link-linux-amd64
#   synus-link-linux-arm64
#   install.sh
# and gets manifest.json written next to them, in the shape the hub reads (engine-go/internal/updates):
#
#   {"agent": {"version", "file", "sha256"},
#    "link":  {"version", "linux-amd64": {"file", "sha256"}, "linux-arm64": {"file", "sha256"}}}
#
# VERSION is <SYNUS_VERSION>+<12 hex chars>. It is validated against the same pattern the hub uses.
set -eu

die() {
  echo "write_manifest: $*" >&2
  exit 1
}

[ "$#" -eq 2 ] || die "usage: write_manifest.sh DIR VERSION"
DIR=$1
VERSION=$2

# Same shape as updates.VersionPattern in engine-go: ^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$
case "$VERSION" in
  "" | *[!A-Za-z0-9._+-]*) die "invalid version '$VERSION'" ;;
esac
[ "$(printf '%s' "$VERSION" | wc -c)" -le 64 ] || die "version too long"

AGENT_FILE="synus-agent-${VERSION}.tar.gz"
LINK_AMD64="synus-link-linux-amd64"
LINK_ARM64="synus-link-linux-arm64"

for f in "$AGENT_FILE" "$LINK_AMD64" "$LINK_ARM64" install.sh; do
  [ -f "$DIR/$f" ] || die "missing $DIR/$f"
done

sum() {
  sha256sum "$DIR/$1" | cut -d' ' -f1
}

AGENT_SUM=$(sum "$AGENT_FILE")
AMD64_SUM=$(sum "$LINK_AMD64")
ARM64_SUM=$(sum "$LINK_ARM64")

cat > "$DIR/manifest.json" <<EOF
{
  "agent": {
    "version": "$VERSION",
    "file": "$AGENT_FILE",
    "sha256": "$AGENT_SUM"
  },
  "link": {
    "version": "$VERSION",
    "linux-amd64": {
      "file": "$LINK_AMD64",
      "sha256": "$AMD64_SUM"
    },
    "linux-arm64": {
      "file": "$LINK_ARM64",
      "sha256": "$ARM64_SUM"
    }
  }
}
EOF

echo "wrote $DIR/manifest.json (version $VERSION)"
