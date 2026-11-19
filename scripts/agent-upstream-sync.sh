#!/usr/bin/env bash
# agent-upstream-sync.sh — pull a stable upstream Hermes Agent release into agent/ (git subtree).
#
# agent/ is a squashed git subtree of NousResearch/hermes-agent (see docs/AGENT-UPDATES.md). This script:
#   1. finds the newest stable upstream tag (vX.Y.Z exactly; no rc/canary) or uses --tag,
#   2. stops if it is not newer than the base of agent/SYNUS_VERSION (vX.Y.Z-synus.N),
#   3. on a new branch sync/hermes-<tag>: git subtree pull --prefix=agent --squash,
#   4. bumps agent/SYNUS_VERSION to <tag>-synus.1 and commits,
#   5. runs agent/tests/synus (includes test_link_contract.py, the synus-link SSE/route contract),
#   6. with --pr: pushes the branch and opens a PR with gh (draft when tests failed).
# .github/workflows/hermes-upstream-sync.yml runs the same thing weekly with --ci --pr.
#
# Exit codes: 0 ok / nothing to do, 1 error, 2 usage, 3 subtree merge conflicts, 4 tests failed (no --pr).
#
# Options:
#   --tag vX.Y.Z      sync this tag instead of the newest stable one
#   --branch NAME     branch name (default sync/hermes-<tag>)
#   --base REF        branch to start from (default: current branch)
#   --skip-tests      do not run tests/synus
#   --pr              push the branch to origin and open a PR (needs gh auth)
#   --ci              non-interactive: on conflict abort the merge and write the file list to
#                     $SYNC_CONFLICTS_FILE (default ./sync-conflicts.txt); write key=value results to
#                     $GITHUB_OUTPUT when set
#   --dry-run         only report base/latest and whether a sync is needed
#   --force           sync even when the tag is not newer than SYNUS_VERSION
# Env:
#   UPSTREAM_URL         default https://github.com/NousResearch/hermes-agent.git
#   SYNUS_AGENT_PYTHON   run pytest with this interpreter instead of `uv sync` + `uv run`
#                        (e.g. <dev>/.venvs/synus-agent/Scripts/python on the dev PC)
#   PYTHON_VERSION       uv python version (default 3.14)
set -euo pipefail

UPSTREAM_URL="${UPSTREAM_URL:-https://github.com/NousResearch/hermes-agent.git}"
PYTHON_VERSION="${PYTHON_VERSION:-3.14}"
PREFIX=agent
TAG="" BRANCH="" BASE_REF="" SKIP_TESTS=0 OPEN_PR=0 CI_MODE=0 DRY_RUN=0 FORCE=0

usage() { sed -n '2,32p' "$0" | sed 's/^# \{0,1\}//'; exit "${1:-2}"; }
log() { printf '[agent-sync] %s\n' "$*" >&2; }
die() { log "error: $*"; exit 1; }
out() { # key=value to stdout and, in CI, to $GITHUB_OUTPUT
  printf '%s=%s\n' "$1" "$2"
  if [ -n "${GITHUB_OUTPUT:-}" ]; then printf '%s=%s\n' "$1" "$2" >> "$GITHUB_OUTPUT"; fi
}

while [ $# -gt 0 ]; do
  case "$1" in
    --tag) TAG="${2:-}"; shift 2 ;;
    --branch) BRANCH="${2:-}"; shift 2 ;;
    --base) BASE_REF="${2:-}"; shift 2 ;;
    --skip-tests) SKIP_TESTS=1; shift ;;
    --pr) OPEN_PR=1; shift ;;
    --ci) CI_MODE=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    --force) FORCE=1; shift ;;
    -h|--help) usage 0 ;;
    *) log "unknown option: $1"; usage 2 ;;
  esac
done

is_stable_tag() { printf '%s' "$1" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; }

# latest_release_tag: tag_name of GET /repos/<owner>/<repo>/releases/latest (empty on any failure).
latest_release_tag() {
  local slug auth=()
  slug="$(printf '%s' "$UPSTREAM_URL" | sed -E 's#^.*github\.com[:/]##; s#\.git$##; s#/$##')"
  case "$slug" in */*) ;; *) return 1 ;; esac
  command -v curl >/dev/null || return 1
  if [ -n "${GH_TOKEN:-${GITHUB_TOKEN:-}}" ]; then
    auth=(-H "Authorization: Bearer ${GH_TOKEN:-${GITHUB_TOKEN:-}}")
  fi
  local tag="" try
  for try in auth anon; do  # a stale/foreign token 401s; the endpoint is public
    if [ "$try" = auth ] && [ ${#auth[@]} -eq 0 ]; then continue; fi
    if [ "$try" = anon ]; then auth=(); fi
    tag="$(curl -fsSL --max-time 20 "${auth[@]}" -H "Accept: application/vnd.github+json" \
      "https://api.github.com/repos/$slug/releases/latest" 2>/dev/null \
      | grep -oE '"tag_name"[[:space:]]*:[[:space:]]*"[^"]+"' | head -n1 | sed -E 's/.*"([^"]+)"$/\1/' || true)"
    if [ -n "$tag" ]; then printf '%s\n' "$tag"; return 0; fi
  done
  return 1
}

ROOT="$(git rev-parse --show-toplevel 2>/dev/null)" || die "not inside a git checkout"
cd "$ROOT"
[ -f "$PREFIX/SYNUS_VERSION" ] || die "$PREFIX/SYNUS_VERSION not found (is this the Synus monorepo?)"
[ -n "$(git log -1 --grep="^git-subtree-dir: $PREFIX\$" --format=%H 2>/dev/null)" ] \
  || die "no squashed subtree commit for $PREFIX/ in history (shallow clone? fetch with full depth)"

CUR_VERSION="$(tr -d '[:space:]' < "$PREFIX/SYNUS_VERSION")"
BASE_TAG="${CUR_VERSION%%-synus.*}"
is_stable_tag "$BASE_TAG" || die "cannot read upstream base from SYNUS_VERSION '$CUR_VERSION'"

if [ -n "$TAG" ]; then
  is_stable_tag "$TAG" || die "--tag must look like vX.Y.Z (got '$TAG')"
  git ls-remote --exit-code --tags "$UPSTREAM_URL" "refs/tags/$TAG" >/dev/null \
    || die "upstream has no tag $TAG"
  LATEST="$TAG"
else
  # Upstream also carries an older calendar tag series (v2026.M.D) that sorts above v0.x, and
  # daily "+canary" prereleases; the GitHub "latest release" (non-draft, non-prerelease) is the
  # authority. Fallback without API access: semver tags with a non-calendar major.
  LATEST="$(latest_release_tag || true)"
  if [ -n "$LATEST" ] && is_stable_tag "$LATEST"; then
    log "newest upstream release (GitHub API): $LATEST"
  else
    LATEST="$(git ls-remote --tags --refs "$UPSTREAM_URL" 'v*' \
      | awk '{sub("refs/tags/", "", $2); print $2}' \
      | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | awk -F. '{m=substr($1,2)+0; if (m < 1000) print}' \
      | sort -V | tail -n1 || true)"
    [ -n "$LATEST" ] || die "no stable vX.Y.Z tag found at $UPSTREAM_URL"
    log "newest upstream semver tag (git ls-remote): $LATEST"
  fi
fi

NEWEST="$(printf '%s\n%s\n' "$BASE_TAG" "$LATEST" | sort -V | tail -n1)"
NEEDED=false
if [ "$LATEST" != "$BASE_TAG" ] && [ "$NEWEST" = "$LATEST" ]; then NEEDED=true; fi
BRANCH="${BRANCH:-sync/hermes-$LATEST}"
log "SYNUS_VERSION=$CUR_VERSION base=$BASE_TAG upstream=$LATEST newer=$NEEDED"
out base "$BASE_TAG"
out latest "$LATEST"
out branch "$BRANCH"
out needed "$NEEDED"

if [ "$DRY_RUN" = 1 ]; then exit 0; fi
if [ "$NEEDED" != true ] && [ "$FORCE" != 1 ]; then
  log "agent/ is already on $BASE_TAG (newest stable upstream: $LATEST); nothing to do"
  out result up_to_date
  exit 0
fi

[ -z "$(git status --porcelain --untracked-files=no)" ] \
  || die "working tree has uncommitted changes; commit or stash them first (subtree pull needs a clean tree)"
if git show-ref --verify --quiet "refs/heads/$BRANCH"; then die "local branch $BRANCH already exists"; fi
if [ "$OPEN_PR" = 1 ] && git ls-remote --exit-code --heads origin "$BRANCH" >/dev/null 2>&1; then
  log "origin already has $BRANCH; its PR is the source of truth"
  out result branch_exists
  exit 0
fi

if [ -n "$BASE_REF" ]; then git checkout --quiet "$BASE_REF"; fi
BASE_BRANCH="$(git rev-parse --abbrev-ref HEAD)"
[ "$BASE_BRANCH" != HEAD ] || BASE_BRANCH=main
git checkout --quiet -b "$BRANCH"
log "on branch $BRANCH; pulling $UPSTREAM_URL $LATEST into $PREFIX/ (squash)"

MSG="agent: sync upstream Hermes Agent $LATEST (was $BASE_TAG)"
if ! git subtree pull --prefix="$PREFIX" "$UPSTREAM_URL" "$LATEST" --squash -m "$MSG"; then
  CONFLICTS="$(git diff --name-only --diff-filter=U || true)"
  if [ -z "$CONFLICTS" ]; then die "git subtree pull failed (not a merge conflict); see output above"; fi
  log "merge conflicts:"; printf '  %s\n' $CONFLICTS >&2
  out result conflicts
  if [ "$CI_MODE" = 1 ]; then
    printf '%s\n' "$CONFLICTS" > "${SYNC_CONFLICTS_FILE:-sync-conflicts.txt}"
    git merge --abort || true
  else
    log "resolve them (keep upstream's change, re-apply each '# SYNUS:' edit; see agent/SYNUS_CHANGES.md),"
    log "then: git commit && echo '$LATEST-synus.1' > $PREFIX/SYNUS_VERSION && git commit -am 'bump'"
    log "or give up with: git merge --abort && git checkout - && git branch -D $BRANCH"
  fi
  exit 3
fi

NEW_VERSION="$LATEST-synus.1"
printf '%s\n' "$NEW_VERSION" > "$PREFIX/SYNUS_VERSION"
git add "$PREFIX/SYNUS_VERSION"
git commit --quiet -m "agent: bump SYNUS_VERSION to $NEW_VERSION"
out version "$NEW_VERSION"
log "SYNUS_VERSION -> $NEW_VERSION"

TESTS=skipped
LOG_FILE="${SYNC_TEST_LOG:-${TMPDIR:-/tmp}/agent-sync-tests.log}"
if [ "$SKIP_TESTS" != 1 ]; then
  log "running $PREFIX/tests/synus (log: $LOG_FILE)"
  set +e
  (
    cd "$PREFIX"
    if [ -n "${SYNUS_AGENT_PYTHON:-}" ]; then
      "$SYNUS_AGENT_PYTHON" -m pytest -q -p no:cacheprovider tests/synus
    else
      command -v uv >/dev/null || { echo "uv not found (or set SYNUS_AGENT_PYTHON)"; exit 1; }
      uv sync --locked --python "$PYTHON_VERSION" --extra messaging --group dev \
        || uv sync --python "$PYTHON_VERSION" --extra messaging --group dev \
        || exit 1
      uv run --no-sync pytest -q -p no:cacheprovider tests/synus
    fi
  ) > "$LOG_FILE" 2>&1
  rc=$?
  set -e
  tail -n 25 "$LOG_FILE" >&2 || true
  if [ "$rc" = 0 ]; then TESTS=passed; else TESTS=failed; fi
fi
out tests "$TESTS"
log "tests/synus: $TESTS"

if [ "$OPEN_PR" = 1 ]; then
  command -v gh >/dev/null || die "gh not found; push $BRANCH and open the PR by hand"
  git push --quiet -u origin "$BRANCH"
  BODY="$(mktemp)"
  {
    echo "Automated sync of the agent/ subtree to upstream Hermes Agent \`$LATEST\` (was \`$BASE_TAG\`)."
    echo
    echo "- \`git subtree pull --prefix=agent $UPSTREAM_URL $LATEST --squash\`"
    echo "- \`agent/SYNUS_VERSION\`: \`$CUR_VERSION\` -> \`$NEW_VERSION\`"
    echo "- \`agent/tests/synus\` (incl. synus-link contract \`test_link_contract.py\`): **$TESTS**"
    if [ "$TESTS" = failed ]; then
      echo
      echo '<details><summary>test output (tail)</summary>'
      echo
      echo '```'
      tail -n 80 "$LOG_FILE"
      echo '```'
      echo '</details>'
    fi
    echo
    echo "Before merging: read the upstream release notes for files listed in agent/SYNUS_CHANGES.md, check"
    echo "the bundle builds (agent/scripts/synus/build_bundle.sh), then roll out to a canary server first"
    echo "(Admin > Releases)."
  } > "$BODY"
  DRAFT=()
  if [ "$TESTS" != passed ]; then DRAFT=(--draft); fi
  URL="$(gh pr create --base "$BASE_BRANCH" --head "$BRANCH" "${DRAFT[@]}" \
    --title "Sync agent/ to upstream Hermes Agent $LATEST" --body-file "$BODY")"
  rm -f "$BODY"
  out pr_url "$URL"
  log "opened $URL"
  out result pr_opened
  exit 0
fi

out result synced
if [ "$TESTS" = failed ]; then
  log "tests failed on $BRANCH; see $LOG_FILE"
  exit 4
fi
log "done: branch $BRANCH is ready (push it and open a PR, or rerun with --pr)"
