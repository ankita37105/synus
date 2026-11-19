# Updating Synus Agent from a new Hermes Agent release

Synus Agent is Hermes Agent (Nous Research, MIT) plus a small set of marked edits. Every change we
made to an upstream file carries a `SYNUS:` comment, and every touched file is listed in
`SYNUS_CHANGES.md`. Branding lives in `synus_brand.py`. The persona, guide, skills and config
template live in `overlay/`. Python packages are never renamed, so upstream merges stay mechanical.

`agent/` is a **squashed git subtree** of the Synus monorepo, taken from
`https://github.com/NousResearch/hermes-agent`. There is no `upstream-main` branch and no
`upstream` remote to maintain. This page covers the merge itself. For what happens after you push
(build, canary, waves, rollback), see [docs/AGENT-UPDATES.md](../docs/AGENT-UPDATES.md), which also
has the full ship-to-all-users runbook.

## Automatic path

`.github/workflows/hermes-upstream-sync.yml` in the repo root runs every Monday at 05:23 UTC. You can
also run it by hand, with an optional `tag` and `dry_run`. The workflow only calls
`scripts/agent-upstream-sync.sh --ci --pr`. That script:

1. Picks the newest stable upstream release from GitHub's "latest release". If that call fails, it
   uses semver tags from `git ls-remote`. It ignores rc tags, `+canary` tags and the old date-style
   `v2026.x` series.
2. Stops if `SYNUS_VERSION`'s base is already that release.
3. Creates `sync/hermes-<tag>`, runs `git subtree pull --prefix=agent --squash`, sets
   `SYNUS_VERSION` to `<tag>-synus.1` and commits.
4. Runs `tests/synus`. With `--pr` it pushes and opens a PR, or a draft PR if the tests failed.

When the subtree pull conflicts, the workflow opens one issue listing the files instead of a PR. Then
follow the manual path. A PR opened with the default `GITHUB_TOKEN` does not trigger CI. To fix that,
add a `SYNUS_SYNC_TOKEN` secret, or push a commit to the branch. The repo must allow GitHub Actions to
create pull requests.

`agent/.github/workflows/synus-upstream-sync.yml` and the other workflows under `agent/.github/` never
run, because GitHub only reads the root `.github/`. They are left in place so that merges stay clean.

## Manual path

Start from a clean working tree in the repo root:

```bash
scripts/agent-upstream-sync.sh --dry-run          # what would be synced
scripts/agent-upstream-sync.sh --tag vX.Y.Z       # stops inside the merge on conflicts (exit 3)
```

The script also takes `--branch`, `--base`, `--skip-tests`, `--force` and `--pr`. Set
`SYNUS_AGENT_PYTHON` to use a local venv instead of `uv`.

You can also pull by hand:

```bash
git checkout -b sync/hermes-vX.Y.Z
git subtree pull --prefix=agent https://github.com/NousResearch/hermes-agent vX.Y.Z --squash
```

### Resolving conflicts

Conflicts only happen in files listed in `SYNUS_CHANGES.md`. For each one:

1. Take upstream's version of the surrounding code.
2. Re-apply our edit. Search the old file (`git show main:agent/<file>`) for `SYNUS:` and port
   each marked line or block. They are small by design, for example an import of `synus_brand` or a
   call to one of its helpers.
3. If upstream moved or rewrote the area, work out the edit again from the intent described in
   `SYNUS_CHANGES.md`.
4. `grep -rn "SYNUS:" --include=*.py agent | wc -l` should give the same number before and after the
   merge.

Then look for NEW user-facing branding that upstream introduced:

```bash
git diff <old-squash-commit> HEAD -- agent ':!agent/tests' ':!agent/website' ':!agent/apps' | grep -E '^\+.*(Hermes|Nous)' | head -100
```

Anything the LLM or an end user can see must go through `synus_brand.py` and be listed in
`SYNUS_CHANGES.md`. That includes prompts, CLI and help text, API payloads, service names, and the
outbound `User-Agent` and `X-Title` headers. Also re-check the include and exclude patterns in
`scripts/synus/build_bundle.sh`, which generate its file list. A new upstream app, asset or installer must not ship by accident,
and every shipped file feeds the bundle's content id.

### Verify

In `agent/`, on WSL or Linux:

```bash
uv sync --locked --python 3.14 --extra messaging --extra mcp --extra anthropic --extra documents --group dev
uv run --no-sync pytest -q tests/synus                      # brand, persona, defaults, payloads, link contract
SYNUS_BRAND=0 uv run --no-sync pytest -q tests/<areas you merged by hand>
scripts/synus/build_bundle.sh --id                          # the content id the version will carry
```

`tests/synus/test_link_contract.py` checks that the agent still emits the SSE events, fields and
routes that synus-link uses. It reads the event names from `link/internal/link/*.go`. If it fails,
fix the agent. Edit `EVENT_FLOOR` only when a name is genuinely optional.

Servers install with the extras in `AgentExtras` (`link/internal/update/osenv.go`). If upstream
renames or adds an extra that the agent needs, update that list as well.

If you can, run the agent for real once on a throwaway VPS or WSL. Run `install_overlay.sh`, start the
API server on 127.0.0.1 with a key, call `GET /health` and `GET /v1/models`, send one chat turn, and
check that it calls itself Synus. After the update on a server, `synus-link agent-smoke` does this
check automatically.

### Release

1. `SYNUS_VERSION` is `vX.Y.Z-synus.1`. For a Synus-only fix on the same base, use `-synus.2` and so on.
2. Merge to `main`. The hub image builds the bundle, and no upload is needed.
3. Flag a canary in Admin → Fleet updates and watch the rollout in Admin → Releases. See
   docs/AGENT-UPDATES.md, steps 7 to 10.

## Upstream workflows

Upstream ships about fifty GitHub Actions workflows, for example releases, desktop builds, docs
deploys and Nix. They live under `agent/.github/workflows/`, where GitHub never runs them, so they
need no disabling. Agent CI is the `agent-synus` job in the root `.github/workflows/ci.yml`.

## Things that are deliberately not branded

These are wire and format names that upstream tooling and our synus-link depend on. Do not "fix" them:

- `HERMES_*` environment variables
- `X-Hermes-*` headers
- `hermes.*` object names in API payloads
- the `hermes_cli` and `hermes_*` module names
- `metadata.hermes` in SKILL.md files
- the `.hermes.md` context filename
