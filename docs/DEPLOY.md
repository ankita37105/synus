# Deploying Nexus on a single VPS with Coolify

Target: one VPS (2 vCPU / 4 GB is plenty), one Docker service (`nx-hub`), one persistent
`/data` volume. No Redis, no external database, no object store required.

## Quick checklist (10 minutes)

1. On your PC, generate two secrets (run twice, keep both in a password manager):
   `openssl rand -base64 32`
2. Coolify -> **New Resource -> Private Repository (with GitHub App)** -> `ankita37105/synus`, branch `main`.
3. **Build Pack: Dockerfile**, base directory `/`, Dockerfile `/Dockerfile`.
4. **Ports Exposes:** `8642`. Leave **Ports Mappings empty** (traffic must go through Traefik).
5. **Domain:** `https://your-domain` (or a `https://<name>.<vps-ip>.sslip.io` domain). It must be https:
   the login cookie is `Secure`.
6. **Persistent Storage:** volume `nx-data` mounted at `/data`.
7. **Environment variables** (minimum):
   ```
   NX_MASTER_KEY=<secret 1>
   NX_TOKEN_SECRET=<secret 2>
   NX_TRUST_PROXY=1
   NX_PUBLIC_URL=https://your-domain
   NX_WHOLESALE_KEY=<optional: your OpenRouter key, for users paying with Nexus credit>
   ```
8. **Health check:** path `/api/health`, port `8642`.
9. Deploy, then open `https://your-domain/api/health` (should return ok) and `https://your-domain/`
   to register the first account.

Never set `NX_DEV_FREE_CREDITS` in production. Details for every step follow.

## 1. Prerequisites

- A VPS with Coolify installed (https://coolify.io/docs) and a domain, e.g. `nexus.example.com`.
- A DNS `A` record for that domain pointing at the VPS IP.
- The repo pushed to a Git host Coolify can read (GitHub/GitLab/Gitea).
- Optional: an upstream provider key (OpenRouter or similar) for the wholesale gateway.

## 2. Generate the master key

`NX_MASTER_KEY` is a base64-encoded 32-byte key used to seal stored API keys (BYOK keys,
node credentials). Generate it once, on your own machine:

```sh
sh scripts/genkey.sh            # prints the key
# or manually:
openssl rand -base64 32
```

Store it in your password manager. **If you lose it, sealed keys in the database cannot be
decrypted** (users must re-enter their BYOK keys). Never commit it and never rotate it
without a re-seal plan.

## 3. Create the Coolify service

1. In Coolify: **Project -> New Resource -> Public/Private Repository**, pick the repo and branch.
2. **Build Pack: Dockerfile.** Set the Dockerfile location to the hub's Dockerfile
   (the single image that builds `engine-go/cmd/nx-hub` and embeds the built web panel).
   Build context is the repo root.
3. **Ports Exposes:** `8642` (matches `NX_ADDR=:8642`). Leave **Ports Mappings** empty so the
   container is reachable only through Traefik (required for `NX_TRUST_PROXY=1` to be safe).
4. **Domains:** `https://nexus.example.com`. Coolify's Traefik proxy issues and renews the
   Let's Encrypt certificate automatically; nothing to configure in the app.
   WebSockets (`/ws`) and streaming responses (`/v1/chat/completions`, SSE) pass through
   Traefik without extra settings.
5. **Health check:** path `/api/health`, port `8642`.
6. **Persistent Storage -> Add volume:** name `nx-data`, mount path `/data`.
   This holds `control.db` and `vaults/` (per-user SQLite). Do not skip it, or every
   redeploy wipes your data.
7. Keep to **one replica**. SQLite in WAL mode is single-writer per file; scale up the VPS
   rather than out.

## 4. Environment variables

Set these in **Configuration -> Environment Variables** (mark secrets as runtime-only):

| Variable | Required | Example | Purpose |
|---|---|---|---|
| `NX_ADDR` | no | `:8642` | Listen address inside the container (default `:8642`). |
| `NX_DATA_DIR` | no | `/data` | Where `control.db` and `vaults/` live. Must be the mounted volume (default `/data`). |
| `NX_MASTER_KEY` | **yes** | `<output of genkey.sh>` | Base64 32-byte key sealing stored API keys. |
| `NX_TOKEN_SECRET` | **yes** | `<output of genkey.sh>` | Signs session tokens; must be >= 32 bytes or the hub won't start. Rotating it logs everyone out. |
| `NX_TRUST_PROXY` | **yes on Coolify** | `1` | Use the client IP Traefik appends to `X-Forwarded-For` for login rate limiting. Without it every user shares Traefik's IP and one attacker can lock everyone out. Only set it when the container is not reachable except through the proxy. |
| `NX_WORKER_TOKEN` / `NX_WORKER_USER_ID` | no | | Shared secret + account for the optional Python worker. |
| `NX_DEV_FREE_CREDITS` | no | *(unset)* | Dev only: `1` lets checkout grant credit without payment. Never set in production. |
| `NX_WHOLESALE_KEY` | for resale | `sk-or-...` | Platform's upstream provider key used when a user spends Nexus credits instead of BYOK. Leave unset to run BYOK-only. |
| `NX_PUBLIC_URL` | for payments | `https://nexus.example.com` | Public https origin of the hub, used for webhook and return URLs. |
| `NX_RAZORPAY_KEY_ID` / `NX_RAZORPAY_KEY_SECRET` / `NX_RAZORPAY_WEBHOOK_SECRET` | for Razorpay | | All three required to enable Razorpay. |
| `NX_RAZORPAY_CURRENCY` / `NX_RAZORPAY_FX_RATE` | no / if not USD | `INR` / `84` | Charge currency (default `INR`) and units of it per 1 USD. |
| `NX_NOWPAYMENTS_API_KEY` / `NX_NOWPAYMENTS_IPN_SECRET` | for crypto | | Both required to enable NOWPayments. `NX_NOWPAYMENTS_SANDBOX=1` selects the sandbox. |

Payments are optional and dormant until configured. A gateway is enabled only when all of its variables and `NX_PUBLIC_URL` are set; partial config logs a warning at boot and leaves it disabled. See [PAYMENTS.md](PAYMENTS.md) for provider setup and webhook URLs.

Deploy. First start creates `control.db` in `/data`. Verify:

```sh
curl -s https://nexus.example.com/api/health
```

The web panel is served from the same origin; the OpenAI-compatible endpoint is
`https://nexus.example.com/v1/chat/completions` and sync is `wss://nexus.example.com/ws`.

## 5. Resource limits (keep it light)

In Coolify **Resource Limits**, a sensible cap for the hub is 1 vCPU and 1-1.5 GB RAM.
Idle usage is typically well under 200 MB. Leave headroom for the optional worker below.

## 6. Backup and restore of SQLite

Never copy live `.db` files with `cp` while the hub runs (WAL files can be inconsistent).
Use SQLite's online backup, which `scripts/backup.sh` wraps (`control.db` plus every vault,
gzipped, newest 7 kept by default).

**On the VPS host** (the Coolify volume lives under `/var/lib/docker/volumes/<id>_nx-data/_data`;
find it with `docker volume ls | grep nx-data`):

```sh
sudo apt-get install -y sqlite3
NX_DATA_DIR=/var/lib/docker/volumes/<id>_nx-data/_data \
NX_BACKUP_DIR=/root/nexus-backups NX_BACKUP_KEEP=7 \
  sh scripts/backup.sh
```

Schedule nightly (host crontab, `crontab -e`):

```
17 3 * * * NX_DATA_DIR=/var/lib/docker/volumes/<id>_nx-data/_data NX_BACKUP_DIR=/root/nexus-backups /path/to/repo/scripts/backup.sh >> /var/log/nexus-backup.log 2>&1
```

Or use Coolify's **Scheduled Tasks** to run the script and its **S3 backup** feature / `rclone`
to ship `/root/nexus-backups` off the box. Always keep one copy off the VPS, and keep
`NX_MASTER_KEY` backed up separately from the data.

**Restore:**

1. In Coolify, **Stop** the service.
2. Extract the archive: `tar -xzf nexus-<stamp>.tar.gz`.
3. Copy `<stamp>/control.db` and `<stamp>/vaults/` into the volume's `_data` directory,
   replacing existing files. Delete any stale `control.db-wal` / `control.db-shm`
   (and `*.db-wal` / `*.db-shm` in `vaults/`) first.
4. Make sure ownership matches the container user (`chown -R` to the same uid as the
   existing files).
5. **Start** the service and check `/api/health`. The same `NX_MASTER_KEY` must be set.

Test a restore on a scratch machine at least once.

## 7. Connect the optional Python worker

The worker (`worker/`) runs headless-browser tasks, sandboxed code execution and cron jobs.
It connects **outbound** to the hub (long-poll over HTTPS), so it needs no inbound ports and
can run on the same VPS or on a separate cheap one.

1. Obtain a worker token from the web panel (Settings -> Nodes / Workers), or the
   provisioning API. The token is shown once.
2. Add a second Coolify resource from the same repo: Build Pack **Dockerfile**, base
   directory `worker/`. No domain, no exposed port.
3. Environment variables:

   | Variable | Value |
   |---|---|
   | `NX_HUB_URL` | `https://nexus.example.com` |
   | `NX_WORKER_TOKEN` | the token from step 1 |
   | `NX_WORKER_NAME` | `vps-worker-1` |
   | `NX_MAX_CONCURRENCY` | `1` (each browser task uses a few hundred MB) |

   Other tunables (`NX_TASK_TIMEOUT_S`, `NX_EXEC_MEM_MB`, backoff, etc.) are listed in
   `worker/.env.example`.
4. Add a volume `nx-worker-data` mounted at `/data` so cron jobs (`/data/nx_cron.db`)
   survive redeploys.
5. Deploy and check the logs for a successful login and heartbeat. The node should show as
   online in the panel.

If both run on one 4 GB VPS, cap the worker at about 1.5 GB RAM in Resource Limits.
Alternatively run it on a separate small VPS: the only thing it needs is outbound HTTPS to the hub.

## 8. Updating

Push to the tracked branch (enable Coolify's webhook for auto-deploy) or press **Redeploy**.
The `/data` volume is preserved. Take a backup before upgrades that change the schema.

## 9. Troubleshooting

- **502 from Traefik:** the exposed port must equal the port in `NX_ADDR` (8642).
- **Data gone after redeploy:** the volume is missing or mounted somewhere other than `NX_DATA_DIR`.
- **Stored keys fail to decrypt:** `NX_MASTER_KEY` differs from the one used originally.
- **WebSocket drops:** verify the domain is served via HTTPS and no other proxy in front
  (e.g. a CDN) strips idle connections; the client reconnects and replays from its last `seq_id`.
- **Worker cannot log in:** check `NX_HUB_URL` has no trailing path and the token is current.
