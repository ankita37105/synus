#!/bin/sh
# Emit a fresh base64-encoded 32-byte key suitable for SYNUS_MASTER_KEY.
# Usage: scripts/genkey.sh            -> prints the bare key
#        scripts/genkey.sh --export   -> prints `export SYNUS_MASTER_KEY=...`
set -eu

if command -v openssl >/dev/null 2>&1; then
  key=$(openssl rand -base64 32)
elif [ -r /dev/urandom ]; then
  key=$(head -c 32 /dev/urandom | base64 | tr -d '\n')
else
  echo "genkey.sh: need openssl or /dev/urandom" >&2
  exit 1
fi

case "${1:-}" in
  --export) printf 'export SYNUS_MASTER_KEY=%s\n' "$key" ;;
  "")       printf '%s\n' "$key" ;;
  *)        echo "usage: $0 [--export]" >&2; exit 2 ;;
esac
