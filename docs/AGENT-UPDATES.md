# Taking a new Hermes Agent release

`agent/` is Hermes Agent (Nous Research, MIT) plus our changes, kept as a squashed git subtree.
Every edit we made to an upstream file carries a `# SYNUS:` comment and is listed in
`agent/SYNUS_CHANGES.md`. Our own files (`synus_brand.py`, `overlay/`, `scripts/synus/`,
`tests/synus/`) do not exist upstream, so they never conflict.

This page replaces the merge steps in `agent/UPDATING.md`. That file still explains how to resolve
conflicts and what must stay unbranded; its branches, remotes and `upstream-main` no longer apply.

## 1. Pull the release

Pick a stable tag (no rc, no `+canary`). Start from a clean `main`, on a new branch:

```sh
git checkout -b agent/vX.Y.Z
git subtree pull --prefix=agent https://github.com/NousResearch/hermes-agent vX.Y.Z --squash
```

Count the markers before and after; the numbers should match:

```sh
grep -rn "SYNUS:" --include=*.py agent | wc -l
```

## 2. Resolve conflicts

Conflicts only happen in files listed in `agent/SYNUS_CHANGES.md`. For each one:

1. Take upstream's version of the surrounding code.
2. Re-apply each `# SYNUS:` edit from the old version (`git show main:agent/<file>`).
3. If upstream rewrote the area, redo the edit from the intent in `SYNUS_CHANGES.md`.

Then check for new upstream branding an end user or the model can see, and route it through
`synus_brand.py` (see `agent/UPDATING.md`, "Resolving conflicts").

## 3. Test

Bump `agent/SYNUS_VERSION` to `vX.Y.Z-synus.1`. Then, in `agent/` (WSL or Linux):

```sh
uv sync --locked --python 3.14 --extra messaging --group dev
uv run --no-sync pytest -q tests/synus
```

CI runs the same job on every pull request. Run the upstream tests for any area you had to merge by hand.

## 4. Build and sign the bundle

```sh
bash scripts/release/sign_local.sh --key ~/synus-release-keys/release.key --out dist/release
```

This builds the bundle from `agent/`. See [DEPLOY.md](DEPLOY.md), step 6.

## 5. Canary rollout

1. Publish to the hub and update ONE canary node (your own VPS) first.
2. synus-link installs it beside the old version, checks `/health`, `/v1/models` and a smoke run,
   then switches over.
3. Watch the canary for a day: errors, persona, skills loading, schedules.
4. Then roll out to all nodes. A failed post-update check rolls back automatically.

## Notes

- GitHub only runs workflows in the repo's root `.github/workflows/`. The files under
  `agent/.github/workflows/` (upstream's and `synus-*.yml`) do not run. Agent CI is the
  `agent-synus` job in `.github/workflows/ci.yml`.
- Never edit upstream files without a `# SYNUS:` marker and a `SYNUS_CHANGES.md` entry.
