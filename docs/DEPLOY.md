# Deploying Synus with Coolify

Status: current as of 2026-11-11.

Target: one Coolify server runs the hub container, with a volume for data and a volume for agent bundles. You also need one cheap test VPS to install an agent on.

**Database:** set `DATABASE_URL` to your Coolify Postgres (17 or 18; image `pgvector/pgvector:pg18` adds semantic search). Without it the hub uses SQLite on the `/data` volume. Valkey is optional (only needed for several hub replicas).

## What you need

- A server with Coolify installed. Ubuntu 24.04, 4 vCPU, 8 GB RAM, 80 GB or more. Coolify uses about 1 GB itself. The hub is light.
- A domain, for example `synus.example.com`, with an A record pointing at the server.
- The repo `ankita37105/synus` (branch `main`), connected to Coolify.
- A test VPS: Ubuntu 22.04 or 24.04, amd64 or arm64, 2 GB RAM or more, systemd, and root or sudo access. Outbound HTTPS only.
- Optional: an Uptime Kuma service.
- Optional now, needed for backups: a Cloudflare R2 or Backblaze B2 bucket.
- Two-factor login on your GitHub and Coolify accounts. A push to `main` reaches every connected server (step 6).

## Step 1: Make two secrets (on your PC)

```sh
openssl rand -base64 32
```

Run it twice. Keep both in a password manager. Git Bash on Windows includes `openssl`.

- `SYNUS_TOKEN_SECRET` signs login sessions. Changing it logs everyone out.
- `SYNUS_MASTER_KEY` seals hub-side data. Set it separately, so the two can change independently. If you lose it, data sealed with it cannot be opened.

Never commit either one. Never paste them into chat.

## Step 2: Create the app

1. In Coolify, open your project. Choose **New resource**, then **Application**, then **Private repository (GitHub App)**. Pick `ankita37105/synus` and branch `main`.
2. Build pack: **Dockerfile**. Base directory: `/`. Dockerfile location: `/Dockerfile`.
3. Ports exposes: `8642`. Leave **Ports mappings** empty, so traffic only enters through Coolify's proxy.
4. Domain: `https://synus.example.com`. Coolify's proxy issues and renews the certificate.
5. Health check: path `/api/health`, port `8642`. The image also has its own health check.

Screen names can differ slightly between Coolify versions.

## Step 3: Two volumes

Add two persistent storage volumes to the app:

| Name | Mount path | Holds |
| --- | --- | --- |
| `synus-data` | `/data` | SQLite databases. Must persist. |
| `synus-bundles` | `/data/bundles` (inside the `/data` volume) | Optional override. A `manifest.json` or `install.sh` here replaces the image's build. Normally empty. |

Without `/data`, every redeploy wipes all users. Keep one replica. SQLite allows one writer.

Every deploy builds the agent bundle and the synus-link binaries into the image (`/app/releases`), so servers can update right after a deploy. Files in the bundles volume override that build. See step 6.

## Step 4: Environment variables

Only one variable is required in Coolify. The image sets the paths and the proxy trust, and Coolify provides the public URL.

**Set in Coolify (mark it as secret):**

| Variable | Value | Notes |
| --- | --- | --- |
| `SYNUS_TOKEN_SECRET` | from step 1 | Required. At least 32 bytes after base64 decoding. |

**Optional:**

| Variable | Value | Notes |
| --- | --- | --- |
| `SYNUS_MASTER_KEY` | from step 1 | Recommended. If unset, it is derived from the token secret. |
| `DATABASE_URL` | Postgres URL (recommended) | Set it to your Coolify Postgres internal URL. The hub then stores everything in Postgres (pgvector optional) and runs background jobs there. Unset = SQLite in `/data` (fine for testing). |
| `SYNUS_MODEL_PATH` | *(empty)* | Path to an ONNX MiniLM model for better chat search. Empty uses a simple built-in embedder. |
| `SYNUS_INSTALL_SCRIPT` | *(unset)* | Serve a custom installer. Otherwise the hub serves `install.sh` from the bundles volume if present, else from the image's build. It replaces only the hub URL placeholder. |

**Set by the image (leave unset in Coolify):**

| Variable | Image value | Notes |
| --- | --- | --- |
| `SYNUS_ADDR` | `:8642` | Matches the exposed port. |
| `SYNUS_DATA_DIR` | `/data` | The data volume. |
| `SYNUS_BUNDLE_DIR` | `/data/bundles` | The bundles volume. Files here override the build. |
| `SYNUS_BUILTIN_BUNDLE_DIR` | `/app/releases` | The files the image builds on each deploy: agent bundle, synus-link binaries, `install.sh`, `manifest.json`. |
| `SYNUS_TRUST_PROXY` | `1` | Coolify's proxy is the only way in. Set it empty only if the port is exposed directly. |

**Public URL.** You do not set `SYNUS_PUBLIC_URL` on Coolify. The hub reads Coolify's `COOLIFY_URL`, then `COOLIFY_FQDN`. Set `SYNUS_PUBLIC_URL` (https, no trailing slash) only if you run the hub somewhere else.

Never set `SYNUS_ALLOW_PRIVATE_HOSTS` in production. It turns off the address checks.

Older `NX_*` names still work, with a warning in the log. Use `SYNUS_*`.

## Step 5: Deploy and check

1. Deploy. The first build takes a few minutes. It builds the web app, the Go binary, the agent bundle and the synus-link binaries.
2. Check the health endpoint:

   ```sh
   curl https://synus.example.com/api/health
   ```

   Expected: `{"ok":true,"version":"..."}`.
3. Open `https://synus.example.com` in a browser and sign up. The first account becomes the admin.
4. Check the installer is served: `curl -I https://synus.example.com/install.sh`. It should answer 200.

## Step 6: Updates (no release step)

There is no signing and no publish step. **Pushing to `main` is the release.** For the trust model, see [SECURITY.md](SECURITY.md) section 2.

1. Push to `main`. Coolify rebuilds the hub image. The image builds:
   - the agent bundle `synus-agent-<version>.tar.gz`, from `agent/` (`agent/scripts/synus/build_bundle.sh`);
   - the synus-link binaries for linux amd64 and arm64, from `link/`;
   - `/app/releases/manifest.json` and `install.sh` (`scripts/release/write_manifest.sh`).
2. The version is `<agent/SYNUS_VERSION>+<first 12 characters of the commit>`. Every push gets a new version. Bump `agent/SYNUS_VERSION` (format `vX.Y.Z-synus.N`) when you want a new version name. synus-link uses the same version string.
3. The hub serves the new files. When a server connects, the hub compares its agent and synus-link versions with the manifest. If the server is behind, the hub sends an update. The server downloads the file, checks the sha256 the hub announced, installs it side by side, runs a health check, and rolls back if the check fails. At most 5 servers update at once.

**Local dry run (optional).** To see what the image will build, without Docker:

```sh
scripts/release/build_local.sh --out dist/release
```

The output is the same set of files the image puts in `/app/releases`. Check the script header for options. Do not upload this output anywhere. Nothing reads it except your own inspection.

**Override (optional).** To publish a file without a redeploy, copy it into the bundles volume (`synus-bundles`). Files there take precedence over the build. **Warning:** a file left in the bundles volume keeps overriding the build, so later pushes will not reach servers. Delete the override when you are done. If you copy a `manifest.json` there, it must describe the files next to it.

**Checks after a deploy:**

```sh
curl -fsS https://synus.example.com/install.sh | grep -c '__SYNUS_HUB_URL__'     # expect 0
curl -fsSI 'https://synus.example.com/api/node/link-binary?os=linux&arch=amd64' | grep -i '^x-synus-'
```

The second command should show `X-Synus-Version` and `X-Synus-SHA256`.

**How servers update**

- **Agent:** automatic. The hub sends an update when a server connects and sees a newer version. You can also press **Update** on an online server in the web app to start one now. The server checks the sha256, installs, restarts the agent, and rolls back if the health check fails. A server does not retry a version that failed, until the next version.
- **synus-link:** automatic. The hub sends the update, and synus-link swaps its own binary and restarts. No re-run of the installer is needed. As a fallback, you can re-run the installer on the node. It keeps the registration, and no token is needed:

  ```sh
  curl -fsSL --proto '=https' https://synus.example.com/install.sh | sudo bash -s -- --hub https://synus.example.com
  ```

- A failed update rolls back and reports a failure code to the hub. Check the link journal on the node: `journalctl -u synus-link -n 100`.

**No canary.** Every push reaches every connected server. Test before you push: run the tests in `agent/` (`tests/synus`) and `link/`, and run the local dry run if you changed the build. Watch the first servers after each deploy.

## Step 7: Backups (SQLite now)

The hub writes SQLite files in `/data`. Never copy live `.db` files with `cp`, because the WAL files can be inconsistent. Use SQLite's online backup. `scripts/backup.sh` does this.

1. On the server, install `sqlite3` and get a copy of the repo (for the script):

   ```sh
   sudo apt-get install -y sqlite3
   ```

2. Run a backup. Replace `<id>` with your volume's ID:

   ```sh
   SYNUS_DATA_DIR=/var/lib/docker/volumes/<id>_synus-data/_data \
   SYNUS_BACKUP_DIR=/root/synus-backups SYNUS_BACKUP_KEEP=7 \
     sh scripts/backup.sh
   ```

3. Schedule it nightly with `crontab -e` on the server. Add the same command with a time, for example `17 3 * * *`, and send output to a log file.
4. Copy the backups off the server. Use `rclone` to send `/root/synus-backups` to your R2 or B2 bucket, on a schedule. Keep at least one copy off the server.
5. Back up the two secrets from step 1 separately, in your password manager. A backup without them cannot be fully restored.
6. Test a restore on a scratch machine at least once.

**Restore:**

1. In Coolify, stop the app.
2. Extract the archive: `tar -xzf synus-<stamp>.tar.gz`.
3. Copy `<stamp>/control.db` and `<stamp>/vaults/` into the `synus-data` `_data` folder. Replace the old files. Delete any old `*-wal` and `*-shm` files first.
4. Make the owner match the container user, which is UID 10001: `chown -R 10001:10001 <data folder>`.
5. Start the app. Check `/api/health`.

**Coming:** Postgres backups through Coolify's S3 storage. Not available until Postgres is in the code.

## Step 8: Test VPS

The installer supports Ubuntu and Debian only, with systemd. The test VPS needs:

- Ubuntu 22.04 or 24.04, amd64 or arm64.
- 2 GB RAM or more.
- Outbound HTTPS to your hub domain.
- Either the root password or SSH key (for the SSH path), or nothing extra (for the one-line path).

Two ways to connect it, both described in ARCHITECTURE.md:

- **SSH path:** in the web app, add a server with its address and login. Compare the fingerprint, then confirm.
- **One-line path:** in the web app, create a join token. On the VPS, run the command the app shows. It has this form (the token travels in the environment, not in the command's arguments):

  ```sh
  curl -fsSL --proto '=https' https://synus.example.com/install.sh | SYNUS_JOIN_TOKEN=<token> sudo --preserve-env=SYNUS_JOIN_TOKEN bash -s -- --hub https://synus.example.com
  ```

  The token is valid for 30 minutes and works once. `--preserve-env` must be allowed by the user's sudo rule. The stock Ubuntu `%sudo ALL=(ALL:ALL) ALL` should allow it, but this is not tested here: check it on your test VPS. If sudo refuses, connect as root instead.

The agent gets no apt packages and no sudo by default. Add `--allow-apt` to the command if you want it to install packages. The one-line path gives Synus no SSH access, so it is the safer choice.

## Step 9: Coming: Postgres and Valkey

Not in the code yet. Do not create these resources until the code lands. The plan:

- A PostgreSQL 18 standalone resource with the `pgvector/pgvector:pg18` image (pgvector is optional; without it search is full-text only).
- A Valkey standalone resource.
- New environment variables for their internal URLs, and S3 backups for Postgres.

Status: SQL migrations are in `engine-go/internal/store/pg/migrations/`. The Go Postgres store is still a stub. Nothing connects to either service yet.

## What to give the developer

Send these through a password manager or an env file on your PC. Do not paste them in chat. Rotate each one after setup.

- [ ] Coolify URL and an API token (Keys & Tokens in Coolify settings).
- [ ] The domain name, and confirmation that its A record points at the server.
- [ ] SSH access to the Coolify server (host, port, user). Used for volume copies and backups.
- [ ] The test VPS: IP address, SSH user, and either a dedicated password or key. Or say you will use the one-line command.
- [ ] Backup bucket details for R2 or B2: bucket name, endpoint, and a write-only key for backups.
- [ ] Uptime Kuma URL, if you set it up.
- [ ] Later, when Postgres and Valkey land: their internal URLs.
- [ ] Confirmation that GitHub and Coolify both have two-factor login on.
- [ ] The two secrets from step 1. Set them in Coolify yourself rather than sending them.
