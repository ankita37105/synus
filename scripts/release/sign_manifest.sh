#!/bin/sh
# sign_manifest.sh - write MANIFEST.sig, the detached ed25519 signature of a release manifest
# (docs/RELEASE-SIGNING.md). Called by write_manifest.sh when SYNUS_RELEASE_SIGNING_KEY is set;
# can also be run on its own, e.g. after something rewrote manifest.json.
#
# Usage: sh scripts/release/sign_manifest.sh MANIFEST
#
#   SYNUS_RELEASE_SIGNING_KEY  required: base64 32-byte ed25519 seed (or 64-byte private key),
#                              or the path of a file holding it (release.key from keygen).
#   SYNUS_RELEASE_PUBLIC_KEY   optional: base64 public key; the new signature is checked
#                              against it, so a build signed with the wrong key fails here.
#
# MANIFEST.sig is one line: base64 of the 64-byte signature over MANIFEST's exact bytes.
# Uses `go run sign_manifest.go` when Go is available, else openssl >= 3 (pkeyutl -rawin).
#
# Keygen (once, on an offline machine; never commit the private key):
#   go run scripts/release/sign_manifest.go keygen -out ~/synus-release-key
set -eu

die() {
  echo "sign_manifest: $*" >&2
  exit 1
}

[ "$#" -eq 1 ] || die "usage: sign_manifest.sh MANIFEST"
MANIFEST=$1
[ -f "$MANIFEST" ] || die "missing $MANIFEST"
MANIFEST=$(CDPATH= cd -- "$(dirname -- "$MANIFEST")" && pwd)/$(basename -- "$MANIFEST")
[ -n "${SYNUS_RELEASE_SIGNING_KEY:-}" ] || die "SYNUS_RELEASE_SIGNING_KEY is not set"
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

# Key files given as relative paths: make them absolute (the Go path runs from $HERE).
abs() { printf '%s/%s' "$(CDPATH= cd -- "$(dirname -- "$1")" && pwd)" "$(basename -- "$1")"; }
if [ -f "$SYNUS_RELEASE_SIGNING_KEY" ]; then
  SYNUS_RELEASE_SIGNING_KEY=$(abs "$SYNUS_RELEASE_SIGNING_KEY")
  export SYNUS_RELEASE_SIGNING_KEY
fi
if [ -n "${SYNUS_RELEASE_PUBLIC_KEY:-}" ] && [ -f "$SYNUS_RELEASE_PUBLIC_KEY" ]; then
  SYNUS_RELEASE_PUBLIC_KEY=$(abs "$SYNUS_RELEASE_PUBLIC_KEY")
fi

if command -v go >/dev/null 2>&1 && [ -f "$HERE/sign_manifest.go" ] && [ -z "${SYNUS_SIGN_WITH_OPENSSL:-}" ]; then
  # Run from this directory (no go.mod: a stdlib-only single-file program).
  (cd "$HERE" && GOFLAGS= GOWORK=off go run ./sign_manifest.go sign "$MANIFEST")
  if [ -n "${SYNUS_RELEASE_PUBLIC_KEY:-}" ]; then
    (cd "$HERE" && GOFLAGS= GOWORK=off go run ./sign_manifest.go verify "$MANIFEST" "$SYNUS_RELEASE_PUBLIC_KEY") >/dev/null 2>&1 || {
      rm -f "$MANIFEST.sig"
      die "signature does not verify with SYNUS_RELEASE_PUBLIC_KEY (wrong signing key?)"
    }
  fi
  exit 0
fi

command -v openssl >/dev/null 2>&1 || die "need Go or openssl (>= 3) to sign"

umask 077
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT INT TERM

KEY=$SYNUS_RELEASE_SIGNING_KEY
if [ -f "$KEY" ]; then
  KEY=$(grep -v '^[[:space:]]*#' "$KEY" | awk 'NF { print $NF; exit }')
fi
printf '%s' "$KEY" | tr -d ' \r\n' | openssl base64 -d -A > "$TMP/raw" 2>/dev/null || die "SYNUS_RELEASE_SIGNING_KEY is not base64"
LEN=$(wc -c < "$TMP/raw" | tr -d ' ')
case "$LEN" in
  32 | 64) ;;
  *) die "SYNUS_RELEASE_SIGNING_KEY must be a 32-byte seed or 64-byte private key (got $LEN bytes)" ;;
esac

# PKCS#8 DER wrapper for an ed25519 seed (RFC 8410): 302e020100300506032b657004220420 || seed.
{
  printf '\060\056\002\001\000\060\005\006\003\053\145\160\004\042\004\040'
  head -c 32 "$TMP/raw"
} > "$TMP/key.der"

openssl pkeyutl -sign -keyform DER -inkey "$TMP/key.der" -rawin -in "$MANIFEST" -out "$TMP/sig.bin" ||
  die "openssl could not sign (need openssl >= 3 with ed25519)"
[ "$(wc -c < "$TMP/sig.bin" | tr -d ' ')" = 64 ] || die "unexpected signature length"

# Self-check against the key's own public half (and SYNUS_RELEASE_PUBLIC_KEY when given).
openssl pkey -inform DER -in "$TMP/key.der" -pubout -outform DER -out "$TMP/pub.der"
openssl pkeyutl -verify -pubin -keyform DER -inkey "$TMP/pub.der" -rawin -in "$MANIFEST" -sigfile "$TMP/sig.bin" >/dev/null ||
  die "signature self-check failed"
if [ -n "${SYNUS_RELEASE_PUBLIC_KEY:-}" ]; then
  PUB=$SYNUS_RELEASE_PUBLIC_KEY
  if [ -f "$PUB" ]; then
    PUB=$(grep -v '^[[:space:]]*#' "$PUB" | awk 'NF { print $NF; exit }')
  fi
  {
    printf '\060\052\060\005\006\003\053\145\160\003\041\000'
    printf '%s' "$PUB" | tr -d ' \r\n' | openssl base64 -d -A
  } > "$TMP/want.der"
  openssl pkeyutl -verify -pubin -keyform DER -inkey "$TMP/want.der" -rawin -in "$MANIFEST" -sigfile "$TMP/sig.bin" >/dev/null 2>&1 ||
    die "signature does not verify with SYNUS_RELEASE_PUBLIC_KEY (wrong signing key?)"
fi

SIG=$(openssl base64 -A -in "$TMP/sig.bin")
printf '%s\n' "$SIG" > "$MANIFEST.sig.tmp"
chmod 0644 "$MANIFEST.sig.tmp"
mv "$MANIFEST.sig.tmp" "$MANIFEST.sig"
echo "signed $MANIFEST -> $MANIFEST.sig (openssl)"
