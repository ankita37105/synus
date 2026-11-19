#!/bin/sh
# write_manifest.sh - write manifest.json for a release directory built by the hub Dockerfile
# (and by scripts/release/build_local.sh). Used by both, so the two cannot drift.
#
# Usage: sh scripts/release/write_manifest.sh DIR VERSION [LINK_VERSION]
#
# DIR must already contain:
#   synus-agent-VERSION.tar.gz
#   synus-link-linux-amd64
#   synus-link-linux-arm64
#   install.sh
# and gets manifest.json written next to them (plus manifest.json.sig when SYNUS_RELEASE_SIGNING_KEY
# is set: see sign_manifest.sh), in the shape the hub reads (engine-go/internal/updates):
#
#   {"agent": {"version", "file", "sha256"},
#    "link":  {"version", "linux-amd64": {"file", "sha256"}, "linux-arm64": {"file", "sha256"}}}
#
# VERSION is the agent version, <SYNUS_VERSION>+<12 hex chars>. LINK_VERSION (default VERSION) is
# the synus-link version, so a change to only one of agent/ and link/ updates only that component
# on the nodes (see content_version.sh). Both are validated against the pattern the hub uses.
set -eu

die() {
  echo "write_manifest: $*" >&2
  exit 1
}

{ [ "$#" -eq 2 ] || [ "$#" -eq 3 ]; } || die "usage: write_manifest.sh DIR VERSION [LINK_VERSION]"
DIR=$1
VERSION=$2
LINK_VERSION=${3:-$2}

# Same shape as updates.VersionPattern in engine-go: ^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$
check_version() {
  case "$1" in
    "" | *[!A-Za-z0-9._+-]* | [!A-Za-z0-9]*) die "invalid version '$1'" ;;
  esac
  [ "$(printf '%s' "$1" | wc -c)" -le 64 ] || die "version too long: $1"
}
check_version "$VERSION"
check_version "$LINK_VERSION"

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
    "version": "$LINK_VERSION",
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

echo "wrote $DIR/manifest.json (agent $VERSION, link $LINK_VERSION)"

# Optional release signing (docs/RELEASE-SIGNING.md): with SYNUS_RELEASE_SIGNING_KEY set,
# write manifest.json.sig. Anything that edits manifest.json afterwards must re-sign it
# (sign_manifest.sh MANIFEST). Without the key the release stays unsigned, as before; a
# stale signature from an earlier run is removed since it no longer matches.
if [ -n "${SYNUS_RELEASE_SIGNING_KEY:-}" ]; then
  SIGNER=${SYNUS_SIGN_MANIFEST:-$(dirname -- "$0")/sign_manifest.sh}
  [ -f "$SIGNER" ] || die "SYNUS_RELEASE_SIGNING_KEY is set but $SIGNER is missing (set SYNUS_SIGN_MANIFEST)"
  sh "$SIGNER" "$DIR/manifest.json" || die "signing failed"
else
  rm -f "$DIR/manifest.json.sig"
  echo "manifest is unsigned (SYNUS_RELEASE_SIGNING_KEY not set)"
fi
