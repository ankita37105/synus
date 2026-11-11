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

## 4. Build locally (optional) and push

There is no signing step. The hub image builds the agent bundle on every deploy. To see the
result without Docker:

```sh
scripts/release/build_local.sh --out dist/release
```

Then merge to `main`. Coolify rebuilds the hub, and the hub offers the new version to every
connected server. See [DEPLOY.md](DEPLOY.md), step 6.

## 5. Rollout

There is no canary. Each deploy reaches every connected server (at most 5 at a time).

1. Before you merge: run `tests/synus` and the upstream tests for any area you merged by hand.
2. After the deploy: watch the first servers update. Check errors, persona, skills loading and
   schedules (`systemctl status synus-agent` on a node).
3. A failed health check rolls that node back on its own. A bad change that passes the check
   still reaches every server, so test before you push.

## Notes

- GitHub only runs workflows in the repo's root `.github/workflows/`. The files under
  `agent/.github/workflows/` (upstream's and `synus-*.yml`) do not run. Agent CI is the
  `agent-synus` job in `.github/workflows/ci.yml`.
- Never edit upstream files without a `# SYNUS:` marker and a `SYNUS_CHANGES.md` entry.
