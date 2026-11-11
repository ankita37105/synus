# Updating Synus Agent from a new Hermes Agent release

Synus Agent is Hermes Agent (Nous Research, MIT) plus a small, marked set of edits. Everything we
changed in an upstream file carries a `SYNUS:` comment, and every touched file is listed in
`SYNUS_CHANGES.md`. Branding lives in `synus_brand.py`; persona, guide, skills and config template
live in `overlay/`. Python packages are never renamed, so upstream merges stay mechanical.

Branches and remotes:

- `upstream` remote: `https://github.com/NousResearch/hermes-agent.git`
- `upstream-main`: pristine mirror of upstream (never commit to it)
- `main`: ours

## Automatic path

`.github/workflows/synus-upstream-sync.yml` runs every Monday (and on demand). It picks the newest
stable `vX.Y.Z` tag (no `+canary`, no rc), and if it is newer than the base of `SYNUS_VERSION` it:

1. creates `sync/vX.Y.Z`, merges the tag, bumps `SYNUS_VERSION` to `vX.Y.Z-synus.1`
2. runs the upstream tests with `SYNUS_BRAND=0` and `tests/synus` with the brand on
3. builds the bundle
4. opens a PR (a draft if anything failed)

If the merge conflicts it opens an issue instead. Then use the manual path below.
PRs created with the default `GITHUB_TOKEN` do not trigger `synus-ci.yml`; the sync job already ran
the same checks and reports them in the PR body.

## Manual path

```bash
git fetch upstream --tags
git checkout upstream-main && git merge --ff-only vX.Y.Z   # keep the mirror pristine
git checkout main && git checkout -b sync/vX.Y.Z
git merge vX.Y.Z
```

### Resolving conflicts

Conflicts only occur in files listed in `SYNUS_CHANGES.md`. For each one:

1. Take upstream's version of the surrounding code.
2. Re-apply our edit: search the old file (`git show main:<file>`) for `SYNUS:` and port each marked
   line or block. They are small by design (an import of `synus_brand`, a call to one of its helpers).
3. If upstream moved or rewrote the area, re-derive the edit from the intent in `SYNUS_CHANGES.md`.
4. `grep -rn "SYNUS:" --include=*.py . | wc -l` before and after the merge should match.

Then look for NEW user-facing branding upstream introduced:

```bash
git diff vPREV..vX.Y.Z -- . ':!tests' ':!website' ':!apps' | grep -E '^\+.*(Hermes|Nous)' | head -100
```

Anything the LLM or an end user can see (prompts, CLI/help text, API payloads, service names, outbound
`User-Agent`/`X-Title`) must go through `synus_brand.py` and be listed in `SYNUS_CHANGES.md`.
Also re-check the list of files `build_bundle.sh` excludes (new apps, assets, installers).

### Verify

```bash
uv venv --python 3.14 .venv && uv pip install --python .venv/bin/python -e ".[messaging]" pytest==9.1.1 pytest-asyncio==1.4.0
SYNUS_BRAND=0 .venv/bin/python -m pytest tests -q          # upstream behaviour intact
.venv/bin/python -m pytest tests/synus -q                  # brand, persona, home, defaults, API payloads
scripts/synus/build_bundle.sh --out dist                   # and inspect dist/*.sha256
```

Also run the agent for real once (throwaway VPS/WSL): `install_overlay.sh`, start the API server on
127.0.0.1 with a key, `GET /health`, `GET /v1/models`, one chat turn; confirm it calls itself Synus.

### Release

1. Bump `SYNUS_VERSION` to `vX.Y.Z-synus.1` (a Synus-only fix on the same base: `-synus.2`, ...).
2. Merge the PR into `main`; CI builds `dist/synus-agent-<version>.tar.gz` and `.sha256`.
3. Upload the bundle where the hub serves it.

### Canary rollout

1. The hub pushes the new bundle to ONE canary node (your own VPS) only.
2. synus-link installs it beside the previous version, runs the health and API contract check
   (`/health`, `/v1/models`, a `/v1/runs` smoke run), and switches over.
3. Watch the canary for a day (errors, persona, skills loading, cron jobs).
4. Roll out to all nodes. synus-link keeps the previous version and rolls back automatically if the
   post-update check fails.

## Upstream workflows

Upstream ships about fifty GitHub Actions workflows (releases, desktop builds, docs deploys, Nix, ...)
that would fail or do harm in a private fork. We leave the files in place, so merges stay clean, and
disable them in GitHub instead:

```bash
scripts/synus/disable_upstream_workflows.sh      # needs gh, run once after pushing, and after a sync adds new ones
```

Only `synus-ci.yml` and `synus-upstream-sync.yml` should be active.

## Things that are deliberately not branded

`HERMES_*` environment variables, `X-Hermes-*` headers, `hermes.*` object names in API payloads, the
`hermes_cli`/`hermes_*` module names, `metadata.hermes` in SKILL.md files and the `.hermes.md` context
filename are wire/format names that upstream tooling and our synus-link depend on. Do not "fix" them.
