# Agent and server updates

Status: checked against the code on 2026-11-19 (uncommitted working tree). **Not built yet** marks
things that are not in the code. **Untested on a VPS** marks code that exists and passes unit
tests but has not run on a real server.

`agent/` is Hermes Agent (Nous Research, MIT) plus our changes, kept as a squashed git subtree.
Every edit to an upstream file carries a `# SYNUS:` comment and is listed in
`agent/SYNUS_CHANGES.md`. Our own files (`synus_brand.py`, `overlay/`, `scripts/synus/`,
`tests/synus/`) do not exist upstream, so they never conflict. How to merge and resolve conflicts:
[agent/UPDATING.md](../agent/UPDATING.md).

## Runbook: ship a new customised Hermes to all users

1. **Pull upstream.** On a clean tree (nothing uncommitted):
   ```sh
   scripts/agent-upstream-sync.sh --dry-run        # base vs newest stable upstream release
   scripts/agent-upstream-sync.sh                  # or --tag vX.Y.Z
   ```
   This creates `sync/hermes-<tag>`, runs `git subtree pull --prefix=agent --squash`, sets
   `agent/SYNUS_VERSION` to `<tag>-synus.1`, commits, and runs `agent/tests/synus`. Exit codes:
   0 ok or already current, 1 error, 3 merge conflicts (it stops inside the merge), 4 tests failed.
   The weekly GitHub job (`.github/workflows/hermes-upstream-sync.yml`, Mondays 05:23 UTC, or run it
   by hand) does the same with `--pr`. It opens a PR, or a draft PR if tests fail, or an issue that
   lists the conflicted files.
2. **Keep the SYNUS edits.** Resolve conflicts as described in `agent/UPDATING.md`. The count of
   `SYNUS:` markers must match before and after. Route any new upstream branding through
   `synus_brand.py`.
3. **Bump the version.** The sync sets `vX.Y.Z-synus.1`. For a Synus-only change on the same
   upstream base, bump `-synus.N`. The version string the servers see is
   `<SYNUS_VERSION>+<12-hex content id>`, and only files that ship in the bundle change the id (below).
4. **Test.**
   ```sh
   cd agent && uv sync --locked --python 3.14 --extra messaging --extra mcp --extra anthropic --extra documents --group dev
   uv run --no-sync pytest -q tests/synus      # includes test_link_contract.py (synus-link's view of the agent API)
   ```
   Also run the upstream tests for any area you merged by hand, plus the `link/` and `engine-go/` tests
   if you touched them. CI runs the same on the PR (job `agent-synus` in `.github/workflows/ci.yml`). A PR
   opened with the default token does not trigger CI. Push once by hand, or set `SYNUS_SYNC_TOKEN`.
   Optional local build: `scripts/release/build_local.sh --out dist/release`.
5. **Staging (recommended, not automated).** There is no staging hub in the pipeline. If you have
   one, deploy the branch there and point one test server at it. If you don't, the canary stage
   below is your staging.
6. **Push `main`.** Merge the PR. the deploy pipeline rebuilds the image, and the hub serves the new manifest
   from `/app/releases`. Check it with `curl -fsS https://<hub>/api/node/release` (node token)
   or in **Admin → Releases**.
7. **Canary.** Before the release goes out, flag at least one of your own servers as a canary in
   **Admin → Fleet updates** (or Releases). With no flagged canary, the rollout **waits** at the
   canary stage. The page shows a warning, and nothing updates until you flag one, turn on
   `auto_pick_canary`, or press **Skip**. The canary must stay healthy on the new version for the
   soak time (default 60 minutes).
8. **Waves.** The rollout then moves through waves of 10%, 50% and 100% of servers, each with its
   own soak. A server's place in the waves comes from a hash of release id + node id. A wave pauses
   the rollout once failing servers pass `error_threshold` (default 10% of the wave; a value of 1 or
   more is a server count). A failing canary pauses it straight away.
9. **Monitor.** **Admin → Releases** shows the phase, the waves and soak, `waiting_for_canary`, and
   failures per release. **Admin → Fleet updates** shows every server's versions, its state
   (up to date, outdated, queued, updating, waiting busy, failed, held, auto-update off, unknown) and why it is held. **Resume** retries a paused
   stage, and **Skip** opens the release to everyone now. On a server: `sudo synus status`,
   `sudo synus doctor`, `journalctl -u synus-link -n 100`.
10. **Roll back or pin.** Use **Roll back to previous** or **Pin** (any of the
    last 3) in Admin → Releases, and **Unpin** to return to the latest. The API equivalents are
    `POST /api/admin/releases/rollback`, `POST|DELETE /api/admin/releases/pin`. Servers then
    "update" back to the pinned version, and `/install.sh` serves the pinned release's installer. A pin
    ends on its own when a newer release is published.

## The pipeline in detail

### Build (hub image)

`Dockerfile` builds everything on each deploy:

- **Agent bundle:** `agent/scripts/synus/build_bundle.sh` makes `synus-agent-<version>.tar.gz`.
  The version is `<agent/SYNUS_VERSION>+<id>`, where `id` comes from `build_bundle.sh --id`: sha256
  over the sha256 of each file that ships in the bundle (the `files.lst` it generates), sorted, with file modes
  ignored. Changes to tests, docs, CI or website files no longer change the version, so they no
  longer restart the fleet. The first deploy with this scheme changes the id once.
- **synus-link:** linux amd64 and arm64. The version is `<config.Version>+<12 hex>`, a hash of
  `link/`. The Docker stage uses `find` over the build context, while `build_local.sh` uses
  `content_version.sh` (git-tracked files). The two only match on a clean checkout.
- **Manifest and installer:** `scripts/release/write_manifest.sh` writes
  `/app/releases/manifest.json` (versions and sha256s) next to `install.sh`.
- **Signing (optional, not end to end):** see [RELEASE-SIGNING.md](RELEASE-SIGNING.md). It is
  built in the scripts and on the node. **Not built yet:** the hub endpoint
  `GET /api/node/release-manifest`, a history that keeps the original manifest bytes and
  `manifest.json.sig`, and a Dockerfile that signs after its `jq` rewrite of `.link.version` and
  passes the key as a BuildKit secret. Do not put a key on servers until those exist: every update
  would fail with `manifest_unavailable`.

### Hub scheduling (`engine-go/internal/updates`)

- **Scheduler** (`scheduler.go`):
  - On each hello, and every 10 minutes, it compares each node's agent and link versions with the
    served release.
  - At most 5 nodes update at once (`MaxConcurrent`). Agent, link and installer (host) jobs all
    share these slots, and a node never runs two of them at once.
  - Busy nodes (a running, waiting or just-dispatched task) are deferred and retried every
    30 seconds.
  - A node whose owner turned off `auto_update_servers` (Settings → Servers;
    `PATCH /api/me/settings`) gets no automatic updates.
  - The hub waits up to 75 minutes per update (`DefaultTimeout` = the node's 60-minute
    `NodeAgentUpdateBudget` + 15 minutes). Keep `NodeAgentUpdateBudget` equal to `AgentUpdateBudget`
    in `link/internal/update/osenv.go`.
  - A version that failed on a node is not retried there (`version_failed_before`).
- **Rollout** (`rollout.go`): phases `canary`, then `wave`, then `open`, plus `paused`
  (`paused_phase` says which stage failed). The state is one JSON document in the rollout table.
  - **Settings:** `PUT /api/admin/releases/rollout` takes `soak_minutes`, `canary_nodes`,
    `auto_pick_canary`, `waves` and `error_threshold`. Every field is optional, and a missing
    field (or `soak_minutes: 0`) keeps its current value.
  - **Waves:** `waves: [100]` gives the old canary-then-everyone behaviour. Waves that would add no
    new server are skipped without a soak. With 3 or fewer servers the rollout is effectively
    canary, then everyone.
  - **What counts as failing:** a failed or timed-out update, a server that went back to an older
    version, or 3 or more node-reported errors during the soak. **Not built yet:** nothing calls
    `Scheduler.NoteNodeError` yet, so node-reported errors do not count.
  - **Old hubs:** a hub from before waves that reads a state left in `wave` updates no server
    automatically until an admin presses Skip.
- **History** (`history.go`): it archives each served release in `<SYNUS_BUNDLE_DIR>/history/<id>/`
  (`/data/bundles/history` on the image) and keeps the last 3. Rollback and pin work from there.
- **Fleet view** (`fleet.go`, `GET /api/admin/releases/fleet`): read-only. It lists each node's
  versions, its update state and the reason it is held, including installer holds.

### Node install (`link/internal/update`)

1. The node downloads the file and checks the sha256 the hub announced. If a release public key is
   configured, it also checks the signature (see above; off by default).
2. It installs the agent side by side (`osenv.go`): `uv sync --locked --no-dev --python 3.14` with
   the extras in `AgentExtras` (`messaging`, `mcp`, `anthropic`, `documents`), the overlay, and a smoke
   test with `--version`.
3. It swaps the `current` symlink and restarts the agent.
4. Health checks: `/health`, `/health/detailed` (pid and gateway state) and `/v1/toolsets`.
5. **Smoke turn** (`smoke.go`; untested on a VPS): one real turn that asks the model to reply "OK",
   with a 90-second limit.
   - It **passes** when the run completes, or when the run stops on an approval or clarify prompt.
   - It **skips** when no model is configured; on a provider, key, rate-limit or network error; when
     the agent is busy; or on an old agent. A skip keeps the new version.
   - It **fails** on a code error (ImportError, Traceback and similar), when the agent can't be
     reached, on an admission 5xx, or when the run is never picked up. A failure rolls back.
   - Skip versus fail is decided by matching keywords in the error text. Turn the smoke turn off with
     `SYNUS_AGENT_SMOKE=0`.
   - Each smoke run uses a few tokens on the user's key and leaves one small session behind.
   - `synus-link agent-smoke` runs the same check by hand: exit 0 means passed or skipped, 1 failed.
6. A failed check rolls back to the previous version and reports a failure code. The ack carries
   `smoke` and `smoke_reason`. **Not built yet:** the hub stores these two fields and the admin UI
   shows them.
7. synus-link refuses to swap itself or the agent while a task runs, and answers `busy`. A link
   update swaps the binary through a root-owned systemd unit.

### Installer self-update (host updates)

`install.sh` also updates host-level pieces: systemd units, the browser used for vault logins,
packages, and the link binary. It reaches servers like this:

- **Gated mode (new hub + new link; untested on a VPS):**
  - The link announces the `host_update_gate` capability and reports `host_sha` in hello.
  - The hub answers each hello with `host_update {"allowed":false}`. After that, the link never
    starts an installer run on its own.
  - The hub grants a run (`{"allowed":true,"sha256":X}`, 60-minute timeout) only when all of these
    hold:
    - The served `/install.sh` sha differs from the node's `host_sha`.
    - The user's auto-update setting is on.
    - No pin is active.
    - The rollout allows the node.
    - That sha has not failed on this node before.
    - The node has a free slot in the shared pool of 5.
  - The link runs exactly sha X through the root unit `synus-host-update`, and answers with
    `host_update_mismatch` if what it fetched differs.
  - Retry rules:

    | Result | Retry |
    |---|---|
    | busy, mismatch, check error | after 10 minutes |
    | backoff | after 1 hour |
    | failed, refused, timeout | not until the served installer changes |

  - The link checks 1 minute plus 0–30 minutes (stable per node) after connecting, and every 6 hours.
- **Ungated (old hub, or a hub without a public URL or manifest):** the link fetches `/install.sh`
  and runs it as soon as the sha changes. The per-node jitter above still applies.
- **What `/install.sh` serves** (`LoadInstallScript`):
  1. `SYNUS_INSTALL_SCRIPT`
  2. the pinned release's `history/<id>/install.sh`
  3. `<bundleDir>/install.sh`
  4. `/app/releases/install.sh`

  When you pin an older release, nodes therefore re-run that release's installer.
- **What the installer installs:**
  - It reads `GET /api/node/release` and installs the exact agent and link versions of the active
    release (pinned or latest), not "latest".
  - If the release changes during the install, it fails with "run again".
  - Against an old hub without that endpoint, it falls back to latest.
- **Installer rollback (untested on a VPS):**
  - After restarting the agent, the installer waits for `/health`. If the installed link has
    `agent-smoke`, it also runs that (up to 3 tries).
  - If a newly activated version is unhealthy, it points `current` back to the previous version and
    records `failed_agent` in `release.json`, so the link reports `previously_failed`. It reports
    `agent_install_failed` ("rolled back to Y").
  - If the old version is unhealthy too, it keeps the new version and reports `agent_unhealthy`.
  - The installer's other host changes (units, packages) are **not** rolled back.

### Manual triggers

- **Update** on an online server in the web app starts an agent update now.
- Re-running the installer by hand keeps the registration:
  `curl -fsSL --proto '=https' https://<hub>/install.sh | sudo bash -s -- --hub https://<hub>`.
- **Not built yet:** an "update installer now" admin action. Host jobs only start from the gate.

## Known gaps

- Nothing calls `NoteNodeError` (see Rollout).
- The hub does not store or show the smoke result fields of the ack.
- Signing is not wired end to end. Also, `install.sh` deletes `/etc/synus/release.pub` on every run
  ("retired signing-key scheme"), which removes the node's key file that `signature.go` reads.
- The SSH provisioner's install job defaults to a 20-minute limit
  (`engine-go/internal/provision/queue.go`), shorter than the 60-minute agent budget.
- No staging hub, and no HTTP-level tests for the rollout endpoints.
- `docs/SYNUS-API.md` does not yet document the `host_update` frame, `hello.host_sha`, the rollout
  wave fields, the fleet route or the smoke ack fields.

## Notes

- GitHub only runs workflows in the repo's root `.github/workflows/`. The files under
  `agent/.github/workflows/` (upstream's and the old `synus-upstream-sync.yml`) never run. The
  upstream sync is `.github/workflows/hermes-upstream-sync.yml`.
- Never edit an upstream file without a `# SYNUS:` marker and a `SYNUS_CHANGES.md` entry.
