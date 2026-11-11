#!/usr/bin/env bash
# publish_bundle.sh - lay out a SIGNED synus-agent bundle, SIGNED synus-link binaries and the
# stamped node installer into a SYNUS_BUNDLE_DIR that engine-go (the hub) serves to nodes.
#
# This script never signs anything. Every artifact must already carry its signature sidecars,
# <artifact>.manifest.json and <artifact>.sig, as written by `synus-release sign` on the machine
# that holds the offline release key. This script only needs the PUBLIC release key: it verifies
# every artifact with `synus-release verify`, stamps install.sh with `synus-release
# stamp-installer`, and writes manifest.json. The key itself never has to exist on the hub.
#
# Layout (matches engine-go/internal/httpapi/nodelink.go, nodes.go and relay.go):
#
#   $SYNUS_BUNDLE_DIR/install.sh                              stamped node installer (GET /install.sh)
#   $SYNUS_BUNDLE_DIR/manifest.json                           index of versions and link binaries
#   $SYNUS_BUNDLE_DIR/synus-agent-<VERSION>.tar.gz            agent bundle, versions[<VERSION>].file
#   $SYNUS_BUNDLE_DIR/synus-agent-<VERSION>.tar.gz.manifest.json
#   $SYNUS_BUNDLE_DIR/synus-agent-<VERSION>.tar.gz.sig
#   $SYNUS_BUNDLE_DIR/synus-link-linux-amd64                  GET /api/node/link-binary?os=linux&arch=amd64
#   $SYNUS_BUNDLE_DIR/synus-link-linux-amd64.manifest.json    (+ .sig)
#   $SYNUS_BUNDLE_DIR/synus-link-linux-arm64                  GET /api/node/link-binary?os=linux&arch=arm64
#   $SYNUS_BUNDLE_DIR/synus-link-linux-arm64.manifest.json    (+ .sig)
#
# manifest.json (the hub reads "latest" and "versions"; nodes never read "link" but it is kept for humans):
#
#   {
#     "latest": "<VERSION>",
#     "versions": {"<VERSION>": {"file": "synus-agent-<VERSION>.tar.gz", "sha256": "<64 hex>"}},
#     "link": {
#       "linux-amd64": {"file": "synus-link-linux-amd64", "sha256": "<64 hex>"},
#       "linux-arm64": {"file": "synus-link-linux-arm64", "sha256": "<64 hex>"}
#     }
#   }
#
# Rules enforced here:
#   - Each artifact's signed manifest must name exactly the file it is published as (sign with
#     `--name` if the local file has another name), and the agent manifest must carry VERSION.
#   - Every signature must verify against --release-pub, and the sha256 must match the file.
#   - Published versions are immutable: a version already listed with another sha256 is refused
#     unless FORCE=1.
#   - Publish order: artifacts and their sidecars, then install.sh, then manifest.json last, so
#     the manifest never references a file that is not in place. Each file is staged as a dotfile
#     in the destination and renamed into place (same filesystem, so the rename is atomic).
#   - The release seq (inside the signed manifest) is not checked here: nodes refuse any seq that
#     is not newer than the one they installed, so an old re-publish simply will not install.
#
# Options:
#   --version VER             agent version, e.g. v0.23.1-synus.1 (required)
#   --bundle FILE             signed synus-agent tarball (required; must contain pyproject.toml)
#   --bundle-sha256 X         optional sha256 for the bundle (sha256sum file or 64 hex); must match
#   --link-amd64 FILE         signed synus-link linux/amd64 binary (required)
#   --link-arm64 FILE         signed synus-link linux/arm64 binary (required)
#   --release-pub FILE        release PUBLIC key, base64 or PEM (required)
#   --install-sh FILE         installer template with __SYNUS_RELEASE_PUBKEY__
#                             (default: deploy/node/install.sh of this repo)
#   --no-latest               do not move "latest" to this version
#
# Environment:
#   SYNUS_BUNDLE_DIR   destination directory (required; created if missing)
#   FORCE=1            allow replacing an already published version with a different sha256
#   PYTHON             python 3 interpreter for the manifest merge (default: python3, then python)
#   SYNUS_RELEASE_BIN  synus-release binary to use (default: synus-release on PATH, else built
#                      from link/cmd/synus-release with go)
#
# Requirements: bash, tar, gzip, sha256sum or shasum, python 3 (stdlib only), and either
# synus-release or go. On Windows (Git Bash) the Go and Python programs get native paths via cygpath.
#
# Example (after sign_local.sh, or by hand):
#   SYNUS_BUNDLE_DIR=/srv/synus/bundles bash scripts/release/publish_bundle.sh \
#     --version v0.23.1-synus.1 \
#     --bundle out/synus-agent-v0.23.1-synus.1.tar.gz \
#     --link-amd64 out/synus-link-linux-amd64 --link-arm64 out/synus-link-linux-arm64 \
#     --release-pub ~/synus-release-keys/release.pub

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
LINK_DIR="$ROOT/link"
DEFAULT_INSTALL_SH="$ROOT/deploy/node/install.sh"

usage() {
  sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'
}

die() {
  echo "publish_bundle: $*" >&2
  exit 1
}

need_arg() {
  # need_arg FLAG VALUE
  if [ -z "${2-}" ]; then die "$1 requires a value"; fi
}

VERSION=""
BUNDLE=""
BUNDLE_SHA=""
LINK_AMD64=""
LINK_ARM64=""
RELEASE_PUB=""
INSTALL_SH="$DEFAULT_INSTALL_SH"
SET_LATEST=1

while [ $# -gt 0 ]; do
  case "$1" in
    --version)       need_arg "$1" "${2-}"; VERSION="$2"; shift 2 ;;
    --bundle)        need_arg "$1" "${2-}"; BUNDLE="$2"; shift 2 ;;
    --bundle-sha256) need_arg "$1" "${2-}"; BUNDLE_SHA="$2"; shift 2 ;;
    --link-amd64)    need_arg "$1" "${2-}"; LINK_AMD64="$2"; shift 2 ;;
    --link-arm64)    need_arg "$1" "${2-}"; LINK_ARM64="$2"; shift 2 ;;
    --release-pub)   need_arg "$1" "${2-}"; RELEASE_PUB="$2"; shift 2 ;;
    --install-sh)    need_arg "$1" "${2-}"; INSTALL_SH="$2"; shift 2 ;;
    --no-latest)     SET_LATEST=0; shift ;;
    -h|--help)       usage; exit 0 ;;
    *)               die "unknown argument: $1 (see --help)" ;;
  esac
done

# ---- validate inputs ----------------------------------------------------------------------------

[ -n "${SYNUS_BUNDLE_DIR-}" ] || die "SYNUS_BUNDLE_DIR is not set"
[ -n "$VERSION" ] || die "--version is required"
[ -n "$BUNDLE" ] || die "--bundle is required"
[ -n "$LINK_AMD64" ] || die "--link-amd64 is required (both link binaries are published)"
[ -n "$LINK_ARM64" ] || die "--link-arm64 is required (both link binaries are published)"
[ -n "$RELEASE_PUB" ] || die "--release-pub is required (the PUBLIC release key)"

VERSION_RE='^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$'
if ! [[ "$VERSION" =~ $VERSION_RE ]] || [[ "$VERSION" == *..* ]] || [ "$VERSION" = latest ]; then
  die "invalid version '$VERSION' (allowed: ${VERSION_RE}, no '..', not 'latest')"
fi

FORCE="${FORCE:-0}"

check_file() {
  # check_file LABEL PATH
  [ -f "$2" ] && [ -r "$2" ] || die "$1 is not a readable regular file: $2"
  [ -s "$2" ] || die "$1 is empty: $2"
}

check_file "--bundle" "$BUNDLE"
check_file "--link-amd64" "$LINK_AMD64"
check_file "--link-arm64" "$LINK_ARM64"
check_file "--release-pub" "$RELEASE_PUB"
check_file "--install-sh" "$INSTALL_SH"
for f in "$BUNDLE" "$LINK_AMD64" "$LINK_ARM64"; do
  check_file "signature manifest for $f" "$f.manifest.json"
  check_file "signature for $f" "$f.sig"
done

if command -v sha256sum >/dev/null 2>&1; then
  sha256_of() { sha256sum "$1" | awk '{print $1}'; }
else
  sha256_of() { shasum -a 256 "$1" | awk '{print $1}'; }
fi

# expected_sha VALUE -> prints lowercase hex; VALUE is a sha256sum output file or a bare hex string.
expected_sha() {
  local v="$1" hex
  if [ -f "$v" ]; then
    hex="$(awk 'NF {print $1; exit}' "$v")"
  else
    hex="$v"
  fi
  hex="$(printf '%s' "$hex" | tr 'A-F' 'a-f')"
  if ! [[ "$hex" =~ ^[0-9a-f]{64}$ ]]; then
    die "not a sha256 value: '$v'"
  fi
  printf '%s' "$hex"
}

# native PATH: the spelling a Windows program (Go, synus-release, Windows python) understands.
native() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

find_python() {
  if [ -n "${PYTHON:-}" ]; then printf '%s' "$PYTHON"; return 0; fi
  local c
  # python3 is sometimes a Windows Store stub that prints nothing useful; probe before use.
  for c in python3 python; do
    if command -v "$c" >/dev/null 2>&1 &&
       "$c" -c 'import sys; sys.exit(0 if sys.version_info >= (3, 8) else 1)' >/dev/null 2>&1; then
      printf '%s' "$c"
      return 0
    fi
  done
  die "python 3 not found (set PYTHON=/path/to/python)"
}
PY="$(find_python)"

if [ -n "$BUNDLE_SHA" ]; then
  [ "$(sha256_of "$BUNDLE")" = "$(expected_sha "$BUNDLE_SHA")" ] || die "bundle sha256 does not match --bundle-sha256"
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/publish-bundle.XXXXXX")"
cleanup() { rm -rf "$TMP"; }
trap cleanup EXIT
mkdir -p "$TMP/stage" "$TMP/bin"

# Same safety checks install.sh applies before extracting: gzip tar, no absolute or '..' paths,
# and a pyproject.toml somewhere in the tree.
tar -tzf "$BUNDLE" > "$TMP/list" 2>/dev/null || die "bundle is not a gzip tar archive: $BUNDLE"
if grep -Eq '(^/|(^|/)\.\.(/|$))' "$TMP/list"; then
  die "bundle contains absolute or '..' paths"
fi
grep -Eq '(^|/)pyproject\.toml$' "$TMP/list" || die "bundle has no pyproject.toml; install.sh would reject it"

# ---- the release tool ---------------------------------------------------------------------------

release_tool() {
  if [ -n "${SYNUS_RELEASE_BIN:-}" ]; then printf '%s' "$SYNUS_RELEASE_BIN"; return 0; fi
  if command -v synus-release >/dev/null 2>&1; then command -v synus-release; return 0; fi
  command -v go >/dev/null 2>&1 || die "synus-release is not on PATH and go is not installed (or set SYNUS_RELEASE_BIN)"
  local out="$TMP/bin/synus-release$(go env GOEXE)"
  echo "publish_bundle: building synus-release from $LINK_DIR" >&2
  (cd "$LINK_DIR" && GOFLAGS=-buildvcs=false go build -o "$(native "$out")" ./cmd/synus-release) >&2 ||
    die "could not build synus-release from $LINK_DIR"
  printf '%s' "$out"
}
REL="$(release_tool)"
PUB_N="$(native "$RELEASE_PUB")"

# ---- stage, verify and stamp --------------------------------------------------------------------

BUNDLE_NAME="synus-agent-${VERSION}.tar.gz"
LINK_NAMES=("synus-link-linux-amd64" "synus-link-linux-arm64")

# stage_signed SRC NAME: copy an artifact and its sidecars into $TMP/stage under the published name.
stage_signed() {
  cp -- "$1" "$TMP/stage/$2"
  cp -- "$1.manifest.json" "$TMP/stage/$2.manifest.json"
  cp -- "$1.sig" "$TMP/stage/$2.sig"
}

# verify_signed NAME: verify the staged artifact against the public key; the signed manifest must
# name NAME (and carry VERSION for the agent bundle). Prints the verified sha256.
verify_signed() {
  local name="$1" want_version="${2-}" out
  if ! out="$("$REL" verify --pub "$PUB_N" "$(native "$TMP/stage/$name")" 2>&1)"; then
    die "signature check FAILED for $name: $out (nothing was published)"
  fi
  case "$out" in
    "OK $name version="*) ;;
    OK\ *) local signed_as="${out#OK }"; signed_as="${signed_as%% version=*}"
           die "$name is signed under the file name '$signed_as'; re-sign it with: synus-release sign --name $name ..." ;;
    *) die "unexpected verify output for $name: $out" ;;
  esac
  if [ -n "$want_version" ]; then
    case "$out" in
      "OK $name version=$want_version seq="*) ;;
      *) die "$name is signed for a different version than --version $want_version: $out" ;;
    esac
  fi
  printf '%s' "$out" | sed -n 's/.* sha256=\([0-9a-f]*\)$/\1/p'
}

stage_signed "$BUNDLE" "$BUNDLE_NAME"
BUNDLE_HEX="$(verify_signed "$BUNDLE_NAME" "$VERSION")"
[ "$(sha256_of "$TMP/stage/$BUNDLE_NAME")" = "$BUNDLE_HEX" ] || die "bundle sha256 differs from its signed manifest"

LINK_ENTRIES=()
for arch in amd64 arm64; do
  src="$LINK_AMD64"
  [ "$arch" = arm64 ] && src="$LINK_ARM64"
  name="synus-link-linux-$arch"
  stage_signed "$src" "$name"
  hex="$(verify_signed "$name")"
  [ "$(sha256_of "$TMP/stage/$name")" = "$hex" ] || die "$name sha256 differs from its signed manifest"
  LINK_ENTRIES+=("linux-${arch}|${name}|${hex}")
done

# install.sh: the template must still carry the placeholder (stamped for another key is an error).
STAMPED="$TMP/stage/install.sh"
if ! "$REL" stamp-installer --pub "$PUB_N" "$(native "$INSTALL_SH")" "$(native "$STAMPED")" >/dev/null; then
  die "could not stamp $INSTALL_SH (it needs the __SYNUS_RELEASE_PUBKEY__ placeholder)"
fi
if grep -q '__SYNUS_RELEASE_PUBKEY__' "$STAMPED"; then die "stamped installer still has the release key placeholder"; fi
chmod 0644 "$STAMPED"

# ---- build the new manifest ---------------------------------------------------------------------

DEST="$SYNUS_BUNDLE_DIR"
mkdir -p "$DEST"
MANIFEST="$DEST/manifest.json"
NEW_MANIFEST="$TMP/stage/manifest.json"

"$PY" -I - "$(native "$NEW_MANIFEST")" "$(native "$MANIFEST")" "$VERSION" "$BUNDLE_NAME" "$BUNDLE_HEX" "$SET_LATEST" "$FORCE" \
  "${LINK_ENTRIES[@]}" <<'PY' || die "could not update manifest.json"
import json, os, sys

out, existing, ver, bfile, bsha, set_latest, force = sys.argv[1:8]
link_args = sys.argv[8:]

m = {"latest": "", "versions": {}, "link": {}}
if os.path.exists(existing):
    with open(existing, encoding="utf-8") as f:
        m = json.load(f)
    if not isinstance(m, dict):
        sys.exit("manifest.json: top level must be an object")
    m.setdefault("latest", "")
    m.setdefault("versions", {})
    m.setdefault("link", {})
    if not isinstance(m["versions"], dict) or not isinstance(m["link"], dict):
        sys.exit("manifest.json: versions and link must be objects")

prev = m["versions"].get(ver)
if isinstance(prev, dict) and prev.get("sha256") not in (None, bsha) and force != "1":
    sys.exit(f"version {ver} is already published with sha256 {prev.get('sha256')}; "
             "set FORCE=1 to replace it")

m["versions"][ver] = {"file": bfile, "sha256": bsha}
if set_latest == "1" or not m["latest"]:
    m["latest"] = ver

for item in link_args:
    key, name, sha = item.split("|")
    m["link"][key] = {"file": name, "sha256": sha}

with open(out, "w", encoding="utf-8") as f:
    json.dump(m, f, indent=2, sort_keys=True)
    f.write("\n")
PY

# ---- move into place ----------------------------------------------------------------------------

place() {
  # place NAME MODE: stage as a dotfile in DEST, then rename into place.
  local name="$1" mode="$2" src="$TMP/stage/$1" dst="$DEST/$1" stage
  stage="$DEST/.$name.partial.$$"
  cp -- "$src" "$stage"
  chmod "$mode" "$stage"
  mv -f -- "$stage" "$dst"
}

place_signed() {
  place "$1" 0644
  place "$1.manifest.json" 0644
  place "$1.sig" 0644
}

place_signed "$BUNDLE_NAME"
for name in "${LINK_NAMES[@]}"; do
  place_signed "$name"
  chmod 0755 "$DEST/$name"
done
place "install.sh" 0644
place "manifest.json" 0644

# ---- report -------------------------------------------------------------------------------------

echo "published synus-agent ${VERSION} to ${DEST}"
echo "  bundle:    ${BUNDLE_NAME} sha256=${BUNDLE_HEX}"
for entry in "${LINK_ENTRIES[@]}"; do
  IFS='|' read -r key name hex <<<"$entry"
  echo "  link:      ${name} (${key}) sha256=${hex}"
done
echo "  installer: install.sh (stamped)"
if [ "$SET_LATEST" -eq 1 ]; then echo "  latest:    ${VERSION}"; fi
