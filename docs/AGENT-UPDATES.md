# Taking a new Hermes Agent release

Status: checked against the code on 2026-11-13. Items marked **Not built yet** are not in the code.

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

CI runs the same job on every pull request (job `agent-synus` in `.github/workflows/ci.yml`). Run the
upstream tests for any area you had to merge by hand.

Servers install the agent with `uv sync --locked --no-dev --python 3.14` plus the extras listed in
`AgentExtras` (`link/internal/update/osenv.go`): `messaging`, `mcp`, `anthropic` and `documents`, so hub
connectors, Anthropic keys and the document skills work on servers. If upstream renames or adds an extra the
agent needs, update `AgentExtras` and test with the same extras locally:

```sh
uv sync --locked --python 3.14 --extra messaging --extra mcp --extra anthropic --extra documents --group dev
```

Also check that the agent's `/v1/runs` events and endpoints still match what synus-link expects
(`link/internal/hermes/client.go`, `link/README.md`). A renamed SSE event silently breaks chats on servers.

## 4. Build locally (optional) and push

There is no signing step. The hub image builds the agent bundle on every deploy. To see the
result without Docker:

```sh
scripts/release/build_local.sh --out dist/release
```

Then merge to `main`. Coolify rebuilds the hub, and the hub offers the new version to every
connected server. See [DEPLOY.md](DEPLOY.md), step 6.

## 5. Rollout

There is no canary. Each release reaches every connected server (at most 5 at a time).

The agent version comes from a content hash of `agent/`, so only a change under `agent/` updates the agent
(see [DEPLOY.md](DEPLOY.md), step 6). synus-link refuses to swap itself or the agent while a chat or task is
running on that server and answers `busy`. The hub keeps the last 3 releases in `<SYNUS_BUNDLE_DIR>/history`
(`/data/bundles/history` on the Coolify image).

The hub tells its update scheduler which servers are busy, and it retries the deferred updates every 30 seconds.
Admins can roll back to the previous release, or pin an older archived one, with the release admin API
(`POST /api/admin/releases/rollback`, `POST /api/admin/releases/pin`, `DELETE /api/admin/releases/pin`; see
SYNUS-API.md). There is no panel button for it yet. **Not built yet:** a per-user switch to turn automatic updates
off. Updates are on for every server.

1. Before you merge: run `tests/synus` and the upstream tests for any area you merged by hand.
2. After the deploy: watch the first servers update. Check errors, persona, skills loading and
   schedules (`sudo synus status` and `sudo synus doctor` on a node).
3. A failed health check rolls that node back on its own. A bad change that passes the check
   still reaches every server, so test before you push.

## Notes

- GitHub only runs workflows in the repo's root `.github/workflows/`. The files under
  `agent/.github/workflows/` (upstream's and `synus-*.yml`) do not run. Agent CI is the
  `agent-synus` job in `.github/workflows/ci.yml`.
- Never edit upstream files without a `# SYNUS:` marker and a `SYNUS_CHANGES.md` entry.
