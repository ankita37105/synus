#!/bin/sh
# content_version.sh - print a 12-hex-char content id of a source directory (agent/ or link/).
#
# Usage: sh scripts/release/content_version.sh DIR
#
# The id is the sha256 over "<sha256 of file>  <path relative to DIR>" lines, sorted by path in
# the C locale, so it changes exactly when a file under DIR changes, appears or disappears, and
# not when anything else in the repo does (a web-panel-only change keeps both ids). The file
# set is the one a clean checkout has: inside a git work tree `git ls-files -co
# --exclude-standard` (tracked plus untracked-but-not-ignored); elsewhere (a Docker build
# context without .git) every regular file except __pycache__, *.pyc, .venv, node_modules and
# .git. Use the same DIR contents in both places and the ids match.
set -eu

[ "$#" -eq 1 ] || { echo "usage: content_version.sh DIR" >&2; exit 2; }
DIR=$1
[ -d "$DIR" ] || { echo "content_version: no such directory: $DIR" >&2; exit 1; }
cd "$DIR"

list() {
  if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    git ls-files -co --exclude-standard -- . | while IFS= read -r f; do
      [ -f "$f" ] && [ ! -L "$f" ] && printf '%s\n' "$f"
    done
  else
    find . -type d \( -name .git -o -name __pycache__ -o -name .venv -o -name node_modules \) -prune \
      -o -type f ! -name '*.pyc' -print | sed 's|^\./||'
  fi
}

list | LC_ALL=C sort | while IFS= read -r f; do
  printf '%s  %s\n' "$(sha256sum "$f" | cut -d' ' -f1)" "$f"
done | sha256sum | cut -c1-12
