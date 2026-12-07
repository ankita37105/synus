# Deploying Synus with Coolify

Status: checked against the code on 2026-11-13. Items marked **Not built yet** are not in the code; everything else here is.

Target: one Coolify server runs the hub container, with a volume for data, plus a Postgres database. You also need one cheap test VPS to install an agent on.

## What you need

- A server with Coolify installed. Ubuntu 24.04, 4 vCPU, 8 GB RAM, 80 GB or more. Coolify uses about 1 GB itself. The hub is light.
- A domain, for example `synus.example.com`, with an A record pointing at the server. An `sslip.io` name works for testing.
- The public repo <https://github.com/ankita37105/synus> (branch `main`), or your own fork of it. No GitHub App is needed: Coolify's **Public repository** option works.
- A Postgres 17 or 18 database in Coolify (recommended). The `pgvector/pgvector:pg18` image adds semantic chat search; the plain image gives full-text search only.
- A test VPS (step 8).
- Optional: Valkey, only for several hub replicas or rate limits that survive restarts.
- Optional: an Uptime Kuma service, and an S3-compatible bucket (Cloudflare R2 or Backblaze B2) for backups.
- Two-factor login on your GitHub and Coolify accounts. A push to `main` reaches every connected server (step 6).

## Alternative: plain Docker Compose (no Coolify)

Any Linux host with Docker and a TLS reverse proxy (Caddy, nginx, Traefik) can run Synus from the repo's `docker-compose.yml`.

```sh
git clone https://github.com/ankita37105/synus && cd synus
printf 'SYNUS_TOKEN_SECRET=%s
SYNUS_MASTER_KEY=%s
' "$(openssl rand -base64 32)" "$(openssl rand -base64 32)" > .env
docker compose up -d --build
curl -s http://127.0.0.1:8642/api/health
```

The hub listens on `127.0.0.1:8642` only. Point your proxy at it and serve it over HTTPS on your domain. Back up `.env` (see step 1 for why the master key matters). For Postgres, uncomment the `postgres` service in `docker-compose.yml`, add `POSTGRES_PASSWORD` and `DATABASE_URL` to `.env`. The steps below describe the Coolify route; the environment variables are the same.

## Step 1: Make two secrets (on your PC)

```sh
openssl rand -base64 32
```

Run it twice. Keep both in a password manager. Git Bash on Windows includes `openssl`.

- `SYNUS_TOKEN_SECRET` signs login sessions. Changing it logs everyone out.
- `SYNUS_MASTER_KEY` encrypts keys stored on the hub (**Use on Synus** model keys and connector tokens). **Never change or lose it.** If it changes, every stored model key and connector login becomes unreadable and users must add them again. If you leave it unset, it is derived from `SYNUS_TOKEN_SECRET`, and then changing the token secret has the same effect. Set it.

Both must decode to at least 32 bytes, or the hub refuses to start. Never commit either one. Never paste them into chat.

## Step 2: Create the app

1. In Coolify, open your project. Choose **New resource**, then **Application**, then **Public repository**. Enter `https://github.com/ankita37105/synus` (or your fork's URL) and branch `main`. For a private fork, use **Private repository (GitHub App)** instead.
2. Build pack: **Dockerfile**. Base directory: `/`. Dockerfile location: `/Dockerfile`.
3. Ports exposes: `8642`. Leave **Ports mappings** empty, so traffic only enters through Coolify's proxy.
4. Domain: `https://synus.example.com`. Coolify's proxy issues and renews the certificate.
5. Health check: path `/api/health`, port `8642`. The image also has its own health check.

Screen names can differ slightly between Coolify versions.

## Step 3: Database and volume

1. In the same Coolify project, add **New resource → Database → PostgreSQL**. Use the `pgvector/pgvector:pg18` image if you want semantic search. Copy its **internal** URL. Do not open a public port for it.
2. Add one persistent storage volume to the app:

| Name | Mount path | Holds |
| --- | --- | --- |
| `synus-data` | `/data` | Without Postgres: the SQLite databases and user files. With Postgres: optional overrides in `/data/bundles` and the release history. Keep it either way. |

`/data/bundles` (inside the volume) is an override folder. A `manifest.json` or `install.sh` placed there replaces the image's own build. Normally it is empty (step 6).

With Postgres, users, chats, files and background jobs all live in Postgres. Without `DATABASE_URL`, the hub uses SQLite in `/data`: then the volume must persist, or every redeploy wipes all users, and you must keep one replica.

## Step 4: Environment variables

**Set in Coolify (mark them as secret):**

| Variable | Value | Notes |
| --- | --- | --- |
| `SYNUS_TOKEN_SECRET` | from step 1 | Required. |
| `SYNUS_MASTER_KEY` | from step 1 | Strongly recommended. Never change it (step 1). |
| `DATABASE_URL` | the Postgres internal URL | Recommended. `SYNUS_DATABASE_URL` also works and wins if both are set. Unset = SQLite in `/data` (fine for testing). |

**Optional:**

| Variable | Notes |
| --- | --- |
| `SYNUS_GOOGLE_CLIENT_ID`, `SYNUS_GOOGLE_CLIENT_SECRET` | Gmail, Calendar and Drive connectors. See [GOOGLE-OAUTH.md](GOOGLE-OAUTH.md). |
| `SYNUS_GITHUB_CLIENT_ID`, `SYNUS_GITHUB_CLIENT_SECRET` | GitHub connector. Same guide. |
| `VALKEY_URL` (or `SYNUS_VALKEY_URL`) | Shared sync fan-out and rate limits across replicas. Without it, rate limits reset when the hub restarts. |
| `SYNUS_MODEL_PATH` | Path to an ONNX MiniLM model for better chat search. Empty uses a simple built-in embedder. |
| `SYNUS_INSTALL_SCRIPT` | Serve a custom installer. Otherwise the hub serves `install.sh` from `/data/bundles` if present, else from the image. Only the hub URL placeholder is replaced. |
| `SYNUS_NODE_STALE_AFTER` | A Go duration, for example `2m`. How long a silent server counts as connected before it is marked offline. Default `5m`. |
| `SYNUS_CATALOG_PATH` | A custom connector catalog. Normally unset. |
| `SYNUS_INSTALL_TIMEOUT` | A Go duration, for example `60m`. How long one SSH install may run before it fails with `install_timeout`. Default `45m`. |
| `SYNUS_NODE_LLM_DAILY_BUDGET` | Optional. How many model requests per day one user's servers may send through the hub model proxy. Default `5000`; over it the proxy answers `429`. |

**Set by the image (leave unset in Coolify):**

| Variable | Image value | Notes |
| --- | --- | --- |
| `SYNUS_ADDR` | `:8642` | Matches the exposed port. |
| `SYNUS_DATA_DIR` | `/data` | The data volume. |
| `SYNUS_BUNDLE_DIR` | `/data/bundles` | Override folder. |
| `SYNUS_BUILTIN_BUNDLE_DIR` | `/app/releases` | What the image builds on each deploy: agent bundle, synus-link binaries, `install.sh`, `manifest.json`. |
| `SYNUS_SKILLS_DIR` | `/app/skills` | The skill library used by Synus cloud. |
| `SYNUS_TRUST_PROXY` | `1` | Coolify's proxy is the only way in. Set it empty only if the port is exposed directly. |

**Public URL.** You do not set `SYNUS_PUBLIC_URL` on Coolify. The hub reads `COOLIFY_URL`, then `COOLIFY_FQDN`. Set `SYNUS_PUBLIC_URL` (https, no trailing slash) only if you run the hub somewhere else.

Never set `SYNUS_ALLOW_PRIVATE_HOSTS` in production. It turns off the address checks.

Older `NX_*` names still work, with a warning in the log. Use `SYNUS_*`.

The hub model proxy (for keys set to **Use on Synus**) needs no variable.

## Step 5: Deploy and check

1. Deploy. The first build takes a few minutes. It builds the web app, the Go binary, the agent bundle and the synus-link binaries.
2. Check the health endpoint:

   ```sh
   curl https://synus.example.com/api/health
   ```

   Expected: `{"ok":true,"version":"..."}`.
3. Check the log line `synus-hub: store=postgres ...` in Coolify, so you know the database is in use.
4. Open `https://synus.example.com` in a browser and sign up. The first account becomes the admin.
5. Check the installer is served: `curl -I https://synus.example.com/install.sh`. It should answer 200.

## Step 6: Updates

**Pushing to `main` is the release.** There is no separate publish step. Release signing is optional and not yet wired end to end ([RELEASE-SIGNING.md](RELEASE-SIGNING.md)). For the trust model, see [SECURITY.md](SECURITY.md) sections 1 and 4.15. The full pipeline and the "ship a new Hermes" runbook are in [AGENT-UPDATES.md](AGENT-UPDATES.md).

1. Push to `main`. Coolify rebuilds the hub image. The image builds:
   - the agent bundle `synus-agent-<version>.tar.gz` from `agent/` (`agent/scripts/synus/build_bundle.sh`);
   - the synus-link binaries for linux amd64 and arm64, from `link/`;
   - `/app/releases/manifest.json` and `install.sh` (`scripts/release/write_manifest.sh`).
2. Versions:
   - The agent version is `<agent/SYNUS_VERSION>+<12-hex id>`. The id hashes only the files that ship in the bundle (`build_bundle.sh --id`).
   - The synus-link version is `<link version>+<12 hex of link/>`.
   - A push that changes only tests, docs, CI, the web app or the hub gives no new version, so no server updates or restarts.
   - Bump `agent/SYNUS_VERSION` (format `vX.Y.Z-synus.N`) when you want a new version name.
3. **Staged rollout:**
   - Admin → Releases and Admin → Fleet updates show the rollout. It goes canary → waves of 10% / 50% / 100% → open, with a 60-minute soak by default per stage.
   - **Flag at least one of your own servers as a canary** (Admin → Fleet updates). Until you do, a new release waits at the canary stage and no server updates. The other ways out are `auto_pick_canary` or **Skip**.
   - Failures pause the rollout. **Resume** retries the paused stage, and **Skip** opens the release to every server.
4. **What a server does:**
   - It downloads the file, checks the announced sha256 and installs side by side.
   - It runs health checks plus one smoke turn, and rolls back if they fail.
   - At most 5 servers update at once, and the hub waits up to 75 minutes per update.
   - A server does not retry a version that failed.
   - synus-link refuses to swap while a task runs and reports `busy`, which is not a failure. The hub retries deferred updates every 30 seconds.
   - Users can turn automatic updates off per account (Settings → Servers, `auto_update_servers`).
5. **Installer updates:**
   - New links let the hub decide when `install.sh` re-runs. The hub uses the same 5 slots, the same rollout and the same pin rules.
   - Old links still re-run it as soon as its sha changes.
   - `/install.sh` serves the pinned release's installer while a pin is active, and the installer installs the exact versions of the active release.

**Rollback.**
- The hub archives each release it serves in `/data/bundles/history/<id>/` (under `SYNUS_BUNDLE_DIR`) and keeps the last 3 (`engine-go/internal/updates/history.go`).
- In Admin → Releases, use **Roll back to previous**, **Pin** an archived release, or **Unpin** to return to the latest. The same actions are available in the API: `POST /api/admin/releases/rollback`, `POST /api/admin/releases/pin` `{"id": "<release id>"}`, and `DELETE /api/admin/releases/pin`.
- A pin ends by itself when a newer release is published.
- The override folder (`/data/bundles`, below) also still works.

**Local dry run (optional).** To see what the image will build, without Docker:

```sh
scripts/release/build_local.sh --out dist/release
```

The output is the same set of files the image puts in `/app/releases`. Do not upload it anywhere. Ids match the image only on a clean checkout (and not with `core.autocrlf=true`).

**Override (optional).** To publish a file without a redeploy, copy it into `/data/bundles`. Files there take precedence over the build. **Warning:** a file left there keeps overriding the build, so later pushes will not reach servers. Delete the override when you are done. A `manifest.json` there must describe the files next to it.

**Checks after a deploy:**

```sh
curl -fsS https://synus.example.com/install.sh | grep -c '__SYNUS_HUB_URL__'     # expect 0
curl -fsSI 'https://synus.example.com/api/node/link-binary?os=linux&arch=amd64' | grep -i '^x-synus-'
```

The second command should show `X-Synus-Version` and `X-Synus-SHA256`. Then open Admin → Releases and check the new version and the rollout phase.

**How servers update**

- **Agent:** automatic, through the rollout. You can also press **Update** on an online server in the web app to start one now.
- **synus-link:** automatic. synus-link swaps its own binary through a root-owned systemd unit and restarts. As a fallback, re-run the installer on the node. It keeps the registration:

  ```sh
  curl -fsSL --proto '=https' https://synus.example.com/install.sh | sudo bash -s -- --hub https://synus.example.com
  ```

- A failed update rolls back and reports a failure code. On the node, run `journalctl -u synus-link -n 100`. To rerun the post-update check by hand, run `sudo -u synus-link synus-link agent-smoke`.

**Before you push:** run the tests in `agent/` (`tests/synus`), `link/` and `engine-go/`, and the local dry run if you changed the build. Watch the canary before the waves start.

## Step 7: Backups

**With Postgres (recommended).** In Coolify, open the Postgres resource, then **Backups**. Add your S3 bucket (R2 or B2) under **S3 storages** and schedule a daily backup with retention. Chats, files and users are all in Postgres. Run a test restore into a scratch database at least once.

**With SQLite.** The hub writes SQLite files and user files in `/data`. Never copy live `.db` files with `cp`, because the WAL files can be inconsistent. Use `scripts/backup.sh`, which uses SQLite's online backup:

1. On the server, install `sqlite3` and get a copy of the repo (for the script): `sudo apt-get install -y sqlite3`.
2. Run a backup. Replace `<id>` with your volume's ID:

   ```sh
   SYNUS_DATA_DIR=/var/lib/docker/volumes/<id>_synus-data/_data \
   SYNUS_BACKUP_DIR=/root/synus-backups SYNUS_BACKUP_KEEP=7 \
     sh scripts/backup.sh
   ```

3. Schedule it nightly with `crontab -e`, for example `17 3 * * *`, with output to a log file. Also copy `/data/files`.
4. Copy the backups off the server with `rclone` to your bucket.

Restore (SQLite): stop the app in Coolify; extract the archive; copy `<stamp>/control.db` and `<stamp>/vaults/` into the volume's `_data` folder after deleting old `*-wal` and `*-shm` files; `chown -R 10001:10001 <data folder>`; start the app and check `/api/health`.

**Either way:** back up `SYNUS_TOKEN_SECRET` and `SYNUS_MASTER_KEY` separately, in your password manager. A backup without the master key cannot decrypt hub-stored keys or connector logins.

### Turn on semantic memory: switch Postgres to `pgvector/pgvector:pg18`

If your Postgres runs the plain `postgres` image, memory and chat search are keyword-only. Switching the image turns on vector search. Do not migrate or convert the data: you keep the same data volume, and the hub sets up the vector columns itself.

1. **Check the major version.** In the Postgres terminal in Coolify, run `psql -U postgres -c 'SHOW server_version;'`. The new image must have the same major version (`pg18` for 18.x, `pg17` for 17.x). A different major version cannot read the old data folder.
2. **Dump first.** Run a Coolify backup now (Backups → Backup now) and confirm it reached S3. Also take a local dump from the Postgres terminal: `pg_dumpall -U postgres > /tmp/synus-before-pgvector.sql`. Copy it off the server.
3. **Stop the hub app** in Coolify so nothing writes during the switch.
4. **Change the image.** Open the Postgres resource → **General** → **Image**, set `pgvector/pgvector:pg18` (or `pg17` to match step 1). Leave the volume, user, password and database name as they are. Save and **Restart** the database. Check its logs show `database system is ready to accept connections`.
5. **Start the hub.** On start it creates the `vector` extension (the database user owns the database, so this needs no superuser in Coolify's default setup; if the hub log says `CREATE EXTENSION vector failed`, run `CREATE EXTENSION vector;` once as `postgres`, then restart the hub). It then:
   - adds the `halfvec(384)` column and HNSW index to chat search (`memory_chunks`);
   - converts the shared-memory column (`memories.embedding`) from the keyword-only format to `halfvec(384)` and clears the old vectors. The hub log shows one line with how many memories will be re-embedded.
6. **Re-embed.** Memories are re-embedded automatically by the memory backfill (64 rows every 2 minutes per hub, with the hub's own embedder; no key needed). Search by meaning needs the MiniLM model: set `SYNUS_MODEL_PATH` (Step 4); without it the simple built-in embedder is used and results stay close to keyword search. Check progress with
   `SELECT count(*) FILTER (WHERE embedding IS NULL) AS waiting, count(*) AS total FROM memories WHERE valid_to IS NULL;`
   Old chat messages keep keyword search; new messages get vectors as they arrive.
7. **Check.** In the hub log there is no `pgvector not available` warning after the restart. In the panel, Memory search finds a memory by meaning (for example, search "where I live" for a memory "User is based in Berlin").

To roll back: stop the hub, set the image back to the plain `postgres` image of the same major version, restart Postgres and the hub. The vector columns stay but are unused. If anything is wrong with the data, restore the dump from step 2.

## Step 8: Test VPS

The installer supports Debian 12+ and Ubuntu 22.04+ only, with systemd, on amd64 or arm64. The test VPS needs:

- 2 GB RAM, or 1 GB plus swap. When the server has less than 2 GB RAM, the installer creates a 2 GB swapfile (`/swapfile.synus`) by itself. `--no-swap` skips it. The memory check runs before the join token is used, so a server that is too small fails early and the token stays valid.
- Outbound HTTPS to your hub domain. No inbound ports.
- Either an SSH login with root or sudo (SSH path), or a terminal on the server (one-line path).

Two ways to connect it:

- **SSH path:** in the web app, add a server with its address and login. Compare the host key fingerprint, then confirm.
- **One-line path:** in the web app, choose **Run one command**. On the VPS, run the command the app shows. It has this form (the token travels in the environment, not in the arguments):

  ```sh
  curl -fsSL --proto '=https' https://synus.example.com/install.sh | SYNUS_JOIN_TOKEN=<token> $( [ "$(id -u)" = 0 ] || echo "sudo --preserve-env=SYNUS_JOIN_TOKEN" ) bash -s -- --hub https://synus.example.com
  ```

  `sudo` is added only when you are not root, so the command also works on root-only images. The token is valid for 30 minutes and works once.

**Install options.** On both paths, the panel's **Install options** become installer flags: `--with-docker`, `--with-browser` (system libraries for the agent's web browser) and `--no-swap`. The one-command path adds the ticked options to the command for you. `--with-docker` (root-equivalent) is off by default. The old `--allow-apt` flag is a deprecated no-op: package installs go through the approval-gated root helper (`synus-priv`). `--insecure-dev` is for local testing only. `--reregister` replaces a stale registration and needs a new join token; the one-command path adds it when the server is already registered.

**When an install fails.** The installer writes every step to `/var/log/synus-install.log` (root only; `synus logs install`) and ends with a short error code and message, for example `preflight_failed`, `download_failed`, `link_not_connected` or `join_token_invalid`. It also sends each phase and, on failure, the code, message and a redacted log tail to the hub (`POST /api/node/install-report`). The server card shows the reason and the log tail, with **Retry install** and **Repair** (re-runs the install over SSH with the host key you already confirmed). A server still "installing" 25 minutes after its last report is marked failed with the reason `install_timeout`, so it does not stay stuck after a hub restart.

**Operator commands on the server** (run with sudo): `synus status`, `synus logs [agent|link|apply|install] [-f] [-n N]`, `synus restart [agent|link]`, `synus fingerprint`, `synus doctor`, `synus uninstall`.

**Diagnostics from the panel.** A server detail page shows the agent and link versions (and whether they lag behind the hub), agent health, the last install error and the result of the last update. **Load logs** fetches redacted service logs, preflight results, release files, disk and memory in one go. **Restart agent** waits for running work to finish. The panel does not offer an immediate restart yet; the API accepts `force`.

## If someone else sets this up for you

Share these through a password manager or an env file, never in chat, and rotate each one afterwards.

- [ ] Coolify URL and an API token (Keys & Tokens in Coolify settings).
- [ ] The domain name, and confirmation that its A record points at the server.
- [ ] SSH access to the Coolify server (host, port, user).
- [ ] The Postgres internal URL, or confirmation that you set `DATABASE_URL` yourself.
- [ ] The test VPS: IP address, SSH user, and either a dedicated password or key. Or say you will use the one-line command.
- [ ] Backup bucket details: bucket name, endpoint, and a write-only key.
- [ ] Uptime Kuma URL, if you set it up.
- [ ] Confirmation that GitHub and Coolify both have two-factor login on.
- [ ] The two secrets from step 1. Set them in Coolify yourself rather than sending them.
