#!/usr/bin/env bash
# sign_local.sh - build, sign and lay out a Synus release on the machine that holds the offline
# release key. The key is read from a file path you give; it is never copied, staged in the
# repo, or sent anywhere.
#
#   1. builds synus-release from link/ (or uses SYNUS_RELEASE_BIN / synus-release on PATH)
#   2. builds synus-link for linux/amd64 and linux/arm64 with the release PUBLIC key compiled in
#      (-X .../internal/release.PublicKeyB64) and the version from git
#   3. builds the agent bundle from agent/ in this repo (agent/scripts/synus/build_bundle.sh), or takes
#      --bundle FILE
#   4. signs all three artifacts with `synus-release sign` inside a private staging directory
#      (the signature sidecars are written there, never into the repo or the agent dist folder)
#   5. runs publish_bundle.sh into --out, which verifies every signature against the public key,
#      stamps install.sh and writes manifest.json
#
# The result is a directory ready to copy to the hub's bundle volume (see docs/DEPLOY.md,
# "Publishing a release"). Nothing in it is secret: the key stays where you keep it.
#
# Usage:
#   bash scripts/release/sign_local.sh --key ~/synus-release-keys/release.key --out dist/release
#
# Options:
#   --key FILE          release PRIVATE key, PKCS#8 PEM, written by `synus-release keygen` (required)
#   --pub FILE          release PUBLIC key (default: release.pub next to --key)
#   --out DIR           output directory (required; created if missing)
#   --agent-dir DIR     agent source tree (default: $SYNUS_AGENT_DIR, else agent/ in this repo)
#   --bundle FILE       use this built agent tarball instead of building it; its name must be
#                       synus-agent-<VERSION>.tar.gz
#   --bundle-seq N      agent release seq (default: current unix time). Must strictly increase.
#   --link-seq N        synus-link release seq (default: current unix time). Must strictly increase.
#   --link-version V    synus-link version string (default: git describe of this repo, "link-v" stripped)
#
# Environment: PYTHON (see publish_bundle.sh), SYNUS_RELEASE_BIN, SYNUS_AGENT_DIR.
#
# Seq: nodes refuse any artifact whose seq is not newer than the one they last installed. The
# default (unix time) always increases. If you use a hand counter instead, keep it above every
# seq already published (check the hub's installed versions) and never reuse one.
#
# Windows (Git Bash): run from the repo, e.g. `bash scripts/release/sign_local.sh ...`. Go and
# Python are called with native paths through cygpath.

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
LINK_DIR="$ROOT/link"

usage() {
  sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'
}

die() {
  echo "sign_local: $*" >&2
  exit 1
}

warn() {
  echo "sign_local: warning: $*" >&2
}

need_arg() {
  if [ -z "${2-}" ]; then die "$1 requires a value"; fi
}

KEY=""
PUB=""
OUT=""
AGENT_DIR="${SYNUS_AGENT_DIR:-$ROOT/agent}"
BUNDLE=""
BUNDLE_SEQ=""
LINK_SEQ=""
LINK_VERSION=""

while [ $# -gt 0 ]; do
  case "$1" in
    --key)          need_arg "$1" "${2-}"; KEY="$2"; shift 2 ;;
    --pub)          need_arg "$1" "${2-}"; PUB="$2"; shift 2 ;;
    --out)          need_arg "$1" "${2-}"; OUT="$2"; shift 2 ;;
    --agent-dir)    need_arg "$1" "${2-}"; AGENT_DIR="$2"; shift 2 ;;
    --bundle)       need_arg "$1" "${2-}"; BUNDLE="$2"; shift 2 ;;
    --bundle-seq)   need_arg "$1" "${2-}"; BUNDLE_SEQ="$2"; shift 2 ;;
    --link-seq)     need_arg "$1" "${2-}"; LINK_SEQ="$2"; shift 2 ;;
    --link-version) need_arg "$1" "${2-}"; LINK_VERSION="$2"; shift 2 ;;
    -h|--help)      usage; exit 0 ;;
    *)              die "unknown argument: $1 (see --help)" ;;
  esac
done

# ---- inputs -------------------------------------------------------------------------------------

[ -n "$KEY" ] || die "--key is required (the release private key file)"
[ -n "$OUT" ] || die "--out is required"
[ -f "$KEY" ] && [ -r "$KEY" ] || die "release key not readable: $KEY"
[ -s "$KEY" ] || die "release key is empty: $KEY"
# Absolute paths, for the safety checks below.
abs() { (cd "$(dirname "$1")" && printf '%s/%s' "$(pwd)" "$(basename "$1")"); }
KEY_ABS="$(abs "$KEY")"

# The private key must never be committable (one `git add` from the remote) or sit in the output
# folder (which gets uploaded). Inside the repo it is allowed only under the gitignored .secrets/
# folder, and only if git really ignores it. Checked before anything else touches the disk.
case "$KEY_ABS" in
  "$ROOT"/.secrets/*)
    git -C "$ROOT" check-ignore -q "$KEY_ABS"       || die "refusing: $KEY_ABS is not gitignored; add .secrets/ to .gitignore first" ;;
  "$ROOT"/*) die "refusing: the release key is inside the repo ($KEY_ABS). Keep it in .secrets/release/ (gitignored) or outside the repo" ;;
esac

if [ -z "$PUB" ]; then PUB="$(dirname "$KEY")/release.pub"; fi
[ -f "$PUB" ] && [ -r "$PUB" ] || die "release public key not readable: $PUB (pass --pub)"

mkdir -p "$OUT"
OUT_ABS="$(cd "$OUT" && pwd)"
case "$KEY_ABS" in
  "$OUT_ABS"/*) die "refusing: the release key is inside the output folder ($OUT_ABS)" ;;
esac
case "$(uname -s)" in
  Linux*|Darwin*)
    if perms="$(stat -c %a "$KEY" 2>/dev/null)" && [ "$perms" != 600 ] && [ "$perms" != 400 ]; then
      warn "release key mode is $perms; keep it 0600"
    fi ;;
esac

PUB_B64="$(tr -d ' \t\r\n' < "$PUB")"
[[ "$PUB_B64" =~ ^[A-Za-z0-9+/]{43}=$ ]] || die "$PUB must hold the base64 public key that keygen writes (release.pub)"

if [ -z "$LINK_VERSION" ]; then
  LINK_VERSION="$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo dev)"
  LINK_VERSION="${LINK_VERSION#link-v}"
fi
VERSION_RE='^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$'
[[ "$LINK_VERSION" =~ $VERSION_RE ]] && [[ "$LINK_VERSION" != *..* ]] ||
  die "invalid --link-version '$LINK_VERSION' (allowed: ${VERSION_RE}, no '..')"

if [ -z "$BUNDLE_SEQ" ]; then BUNDLE_SEQ="$(date +%s)"; fi
if [ -z "$LINK_SEQ" ]; then LINK_SEQ="$(date +%s)"; fi
SEQ_RE='^[1-9][0-9]{0,18}$'
[[ "$BUNDLE_SEQ" =~ $SEQ_RE ]] || die "--bundle-seq must be a positive integer"
[[ "$LINK_SEQ" =~ $SEQ_RE ]] || die "--link-seq must be a positive integer"

TMP="$(mktemp -d "${TMPDIR:-/tmp}/sign-local.XXXXXX")"
cleanup() { rm -rf "$TMP"; }
trap cleanup EXIT
STAGE="$TMP/stage"
mkdir -p "$STAGE" "$TMP/bin"

native() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

command -v go >/dev/null 2>&1 || die "go is required to build synus-link and synus-release"

# ---- 1. synus-release -------------------------------------------------------------------------

if [ -n "${SYNUS_RELEASE_BIN:-}" ]; then
  REL="$SYNUS_RELEASE_BIN"
else
  REL="$TMP/bin/synus-release$(go env GOEXE)"
  echo "sign_local: building synus-release"
  (cd "$LINK_DIR" && GOFLAGS=-buildvcs=false go build -o "$(native "$REL")" ./cmd/synus-release) ||
    die "could not build synus-release"
  export SYNUS_RELEASE_BIN="$REL"   # publish_bundle.sh reuses it
fi

# ---- 2. synus-link binaries ---------------------------------------------------------------------

LDFLAGS="-s -w -X github.com/synus/link/internal/config.Version=${LINK_VERSION}"
LDFLAGS="$LDFLAGS -X github.com/synus/link/internal/release.PublicKeyB64=${PUB_B64}"
for arch in amd64 arm64; do
  name="synus-link-linux-$arch"
  echo "sign_local: building $name ($LINK_VERSION)"
  (cd "$LINK_DIR" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOFLAGS=-buildvcs=false \
     go build -trimpath -ldflags "$LDFLAGS" -o "$(native "$STAGE/$name")" ./cmd/synus-link) ||
    die "could not build $name"
  # The binary must carry the public key (otherwise it would fall back to /etc/synus/release.pub).
  grep -aq -- "$PUB_B64" "$STAGE/$name" || die "$name does not contain the release public key"
done

# ---- 3. agent bundle ----------------------------------------------------------------------------

if [ -n "$BUNDLE" ]; then
  [ -f "$BUNDLE" ] && [ -s "$BUNDLE" ] || die "--bundle is not a non-empty file: $BUNDLE"
  base="$(basename "$BUNDLE")"
  [[ "$base" =~ ^synus-agent-(.+)\.tar\.gz$ ]] || die "--bundle must be named synus-agent-<VERSION>.tar.gz"
  AGENT_VERSION="${BASH_REMATCH[1]}"
  cp -- "$BUNDLE" "$TMP/agent-bundle.tar.gz"
  BUNDLE_SRC="$TMP/agent-bundle.tar.gz"
  BUNDLE_NAME="$base"
else
  [ -f "$AGENT_DIR/SYNUS_VERSION" ] || die "no agent source tree at $AGENT_DIR (pass --agent-dir or --bundle)"
  AGENT_VERSION="$(tr -d '[:space:]' < "$AGENT_DIR/SYNUS_VERSION")"
  echo "sign_local: building the agent bundle $AGENT_VERSION from $AGENT_DIR"
  mkdir -p "$TMP/agent-dist"
  bash "$AGENT_DIR/scripts/synus/build_bundle.sh" --out "$TMP/agent-dist" >"$TMP/build.log" 2>&1 ||
    { cat "$TMP/build.log" >&2; die "build_bundle.sh failed"; }
  BUNDLE_NAME="synus-agent-${AGENT_VERSION}.tar.gz"
  BUNDLE_SRC="$TMP/agent-dist/$BUNDLE_NAME"
  [ -s "$BUNDLE_SRC" ] || die "build_bundle.sh did not produce $BUNDLE_NAME"
fi
[[ "$AGENT_VERSION" =~ $VERSION_RE ]] && [[ "$AGENT_VERSION" != *..* ]] && [ "$AGENT_VERSION" != latest ] ||
  die "invalid agent version '$AGENT_VERSION' (from the bundle name or SYNUS_VERSION)"

# ---- 4. sign ------------------------------------------------------------------------------------

sign_one() {
  # sign_one SRC NAME VERSION SEQ: copy into the staging dir and sign it there.
  cp -- "$1" "$STAGE/$2"
  "$REL" sign --key "$(native "$KEY_ABS")" --version "$3" --seq "$4" --name "$2" "$(native "$STAGE/$2")" >/dev/null ||
    die "synus-release sign failed for $2"
  echo "sign_local: signed $2 (version $3, seq $4)"
}

# The agent bundle is copied into the staging dir under its published name. Its sidecars are
# written next to that copy.
sign_one "$BUNDLE_SRC" "$BUNDLE_NAME" "$AGENT_VERSION" "$BUNDLE_SEQ"
# The link binaries were built into the staging dir already; sign them in place.
for arch in amd64 arm64; do
  name="synus-link-linux-$arch"
  "$REL" sign --key "$(native "$KEY_ABS")" --version "$LINK_VERSION" --seq "$LINK_SEQ" --name "$name" "$(native "$STAGE/$name")" >/dev/null ||
    die "synus-release sign failed for $name"
  echo "sign_local: signed $name (version $LINK_VERSION, seq $LINK_SEQ)"
done

# ---- 5. publish into the output folder ----------------------------------------------------------

echo "sign_local: verifying, stamping install.sh and writing manifest.json into $OUT"
SYNUS_BUNDLE_DIR="$OUT" bash "$ROOT/scripts/release/publish_bundle.sh" \
  --version "$AGENT_VERSION" \
  --bundle "$STAGE/$BUNDLE_NAME" \
  --link-amd64 "$STAGE/synus-link-linux-amd64" \
  --link-arm64 "$STAGE/synus-link-linux-arm64" \
  --release-pub "$PUB" \
  --install-sh "$ROOT/deploy/node/install.sh"

echo
echo "sign_local: done. Upload the contents of $OUT to the hub's bundle directory (SYNUS_BUNDLE_DIR)."
echo "Keep the release key offline. Do not copy it to the hub, CI or the output folder."
