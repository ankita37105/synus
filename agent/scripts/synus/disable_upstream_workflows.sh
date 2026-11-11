#!/usr/bin/env bash
# Disable every GitHub Actions workflow except the Synus ones (run once after pushing the fork, and
# again after an upstream sync adds new workflow files). Requires the gh CLI, authenticated.
#   scripts/synus/disable_upstream_workflows.sh [owner/repo]
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
REPO_ARG=()
[ $# -ge 1 ] && REPO_ARG=(--repo "$1")
command -v gh >/dev/null || { echo "gh CLI not found" >&2; exit 1; }
for f in "$ROOT"/.github/workflows/*.y*ml; do
  name="$(basename "$f")"
  case "$name" in synus-*) continue ;; esac
  if gh workflow disable "$name" "${REPO_ARG[@]}" >/dev/null 2>&1; then
    echo "disabled $name"
  else
    echo "skipped  $name (not registered yet, or already disabled)"
  fi
done
