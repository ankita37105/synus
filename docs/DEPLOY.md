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
| `synus-bundles` | `/data/bundles` (inside the `/data` volume) | Agent bundle, synus-link binaries, `manifest.json`, `install.sh` |

Without `/data`, every redeploy wipes all users. Keep one replica. SQLite allows one writer.

The image also ships a signed release in `/app/releases`, so servers can connect right after a deploy. Files in the bundles volume override it. See step 6.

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
| `SYNUS_INSTALL_SCRIPT` | *(unset)* | Serve a custom installer. Otherwise the hub serves the first stamped `install.sh` it finds: in the bundles volume, then the image's release. With none stamped it answers 503 `installer_not_stamped`. See step 6. |

**Set by the image (leave unset in Coolify):**

| Variable | Image value | Notes |
| --- | --- | --- |
| `SYNUS_ADDR` | `:8642` | Matches the exposed port. |
| `SYNUS_DATA_DIR` | `/data` | The data volume. |
| `SYNUS_BUNDLE_DIR` | `/data/bundles` | The bundles volume. Files here override the built-in release. |
| `SYNUS_BUILTIN_BUNDLE_DIR` | `/app/releases` | The signed release built into the image (`releases/current/`). |
| `SYNUS_TRUST_PROXY` | `1` | Coolify's proxy is the only way in. Set it empty only if the port is exposed directly. |

**Public URL.** You do not set `SYNUS_PUBLIC_URL` on Coolify. The hub reads Coolify's `COOLIFY_URL`, then `COOLIFY_FQDN`. Set `SYNUS_PUBLIC_URL` (https, no trailing slash) only if you run the hub somewhere else.

Never set `SYNUS_ALLOW_PRIVATE_HOSTS` or `SYNUS_ALLOW_UNSTAMPED_INSTALLER` in production. The first turns off the address checks. The second serves an installer that is not stamped.

Older `NX_*` names still work, with a warning in the log. Use `SYNUS_*`.

## Step 5: Deploy and check

1. Deploy. The first build takes a few minutes. It builds the web app and the Go binary.
2. Check the health endpoint:

   ```sh
   curl https://synus.example.com/api/health
   ```

   Expected: `{"ok":true,"version":"..."}`.
3. Open `https://synus.example.com` in a browser and sign up. The first account becomes the admin.
4. Check the installer is served: `curl -I https://synus.example.com/install.sh`. It should answer 200 from the release built into the image. A 503 `installer_not_stamped` means `releases/current/` was missing or unstamped when the image was built; see step 6.

## Step 6: Publish a release (signed)

Releases are signed on an offline machine. The hub stores and serves the signed files and never holds the release key. A node installs or updates only artifacts whose signature checks against the public key it pinned at install time.

**The release that ships with the image (the default).** `releases/current/` in the repo holds a signed release, described in `releases/README.md`. The Dockerfile copies it to `/app/releases`, and the hub serves it whenever the bundles volume has no `manifest.json` or `install.sh` of its own. So server connections work right after a deploy, with no upload. To publish a new release this way, sign into `releases/current/` with `sign_local.sh --out releases/current` (see "Each release" below), commit that folder, and deploy. Uploading files to the bundles volume (step 4 below) is only needed to publish without a redeploy. Volume files take precedence over the image's release.

**One time: create the release key (an offline machine, never the hub or CI)**

```sh
(cd link && go build -o "../dist/synus-release$(go env GOEXE)" ./cmd/synus-release)
"dist/synus-release$(go env GOEXE)" keygen --out ~/synus-release-keys
```

- `release.key` is the private key (mode 0600). Keep it offline, on an encrypted disk or in your password manager, and outside the repo.
- `release.pub` is the public key. `keygen` prints its fingerprint. Publish the fingerprint somewhere independent of the hub (the README or your website). The installer prints the fingerprint of the key it pins, and users compare the two.
- Losing the key means existing nodes get no further updates (they keep running). A leaked key lets whoever holds it feed malicious bundles to every node that trusts it, until you rotate.

**Each release**

1. Bump the versions: `agent/SYNUS_VERSION` (format `vX.Y.Z-synus.N`), and tag `link-vX.Y.Z` if synus-link changed. Commit.
2. On your PC, sign and lay out the release:

   ```sh
   bash scripts/release/sign_local.sh --key ~/synus-release-keys/release.key --out dist/release
   ```

   This builds synus-link for linux/amd64 and arm64 with the public key compiled in. It builds the agent bundle from `agent/`, signs all three artifacts, verifies every signature against `release.pub`, stamps `install.sh`, and writes `dist/release/` with `manifest.json`. Options: `--bundle FILE` (a tarball you already built), `--agent-dir DIR`, `--link-version V`, `--bundle-seq N` and `--link-seq N`. The seq defaults to the current unix time, which always increases. `--help` lists everything.
3. Keep older versions listed. Before the first publish into a new `dist/release`, copy the hub's current `manifest.json` into that folder. The publish step merges into the existing file.
4. Upload to the hub (optional: skip it if the release is committed as `releases/current/` and you redeploy). Copy everything in `dist/release/` into the bundles volume (`synus-bundles`, the `SYNUS_BUNDLE_DIR` from step 3). Old files are not deleted, so nodes that are mid-download are not affected. The hub reads the folder on each request, so no restart is needed.

   ```sh
   scp dist/release/* root@SERVER:/tmp/synus-release/
   ssh root@SERVER 'D=$(docker volume inspect -f "{{ .Mountpoint }}" "$(docker volume ls -q | grep synus-bundles | head -1)") && cp -p /tmp/synus-release/* "$D"/ && chmod 644 "$D"/* && chmod 755 "$D"/synus-link-linux-*'
   ```

5. Check. The installer must be stamped (no placeholder left), and the link binary must carry its signature headers:

   ```sh
   curl -fsS https://synus.example.com/install.sh | grep -c '__SYNUS_RELEASE_PUBKEY__'     # expect 0
   curl -fsSI 'https://synus.example.com/api/node/link-binary?os=linux&arch=amd64' | grep -i '^x-synus-'
   ```

   A 503 `installer_not_stamped` means the installer in the bundles folder still has the template placeholder. Sign again with `sign_local.sh`; do not copy `deploy/node/install.sh` in by hand. If the volume's `install.sh` is the trouble, delete it to fall back to the image's release.

**How nodes update**

- Agent: in the web app, open **Servers** and press **Update** on an online server. The node downloads the bundle, checks the manifest signature and the seq, installs, restarts the agent, and rolls back if the health check fails. It refuses any seq that is not newer than the one it has, so downgrades are impossible. There is no canary yet: update one test node first.
- synus-link: re-run the installer on the node. This upgrades the link binary and keeps the registration. No token is needed for an existing node:

  ```sh
  curl -fsSL --proto '=https' https://synus.example.com/install.sh | sudo bash -s -- --hub https://synus.example.com
  ```

- A node that refuses a file logs `release signature check FAILED` (or a downgrade message) to the journal: `journalctl -u synus-link -n 100`.

**CI and signing**

Release CI (`.github/workflows/release-link.yml`) builds synus-link unsigned with checksums. It signs only if you add the repository secret `SYNUS_RELEASE_KEY` (and the variable `SYNUS_RELEASE_PUBKEY`). That is a trade-off: the private key then lives in GitHub, and anyone who can change workflows or read secrets in the repo can sign releases. The default keeps the key offline. The agent bundle is built and signed locally, so there is no agent release workflow.

**Key rotation**

Create a new key in a new directory, sign a release with it, and upload it. Then re-run the installer on every node. A node takes the pinned key from the installer it downloads, so the hub must serve the new stamped installer before you re-run. Until a node is re-run, it refuses artifacts signed with the new key. Check the fingerprint the installer prints against the one you published. After a suspected leak, rotate at once: until then, anyone with the old key can publish a higher seq that nodes will install.

**Not signed:** `install.sh` itself. A node trusts the installer it fetched over TLS from your hub. The fingerprint comparison is the defence against a hub that serves another key.

**Development only:** `SYNUS_ALLOW_UNSTAMPED_INSTALLER=1` makes a development hub serve the repo's unstamped `deploy/node/install.sh` with a warning. That installer works only with `--release-pubkey`. Never set it in production.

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
- [ ] The two secrets from step 1. Set them in Coolify yourself rather than sending them.
