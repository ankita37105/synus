# nx-worker

Small Python worker for Nexus. It connects outbound to **nx-hub**, pulls tasks, runs
tools (headless browser, sandboxed code execution, cron scheduling) and streams events back.
No inbound ports are needed.

## How it connects

1. `POST /api/worker/login` with `NX_WORKER_TOKEN` returns a short-lived bearer token.
2. Long-polls `GET /api/worker/tasks/next?wait=...` (204 means no work yet).
3. Posts progress and results to `POST /api/worker/events`.
4. Sends `POST /api/worker/heartbeat` periodically.

On auth expiry it re-logs in; on network errors it backs off exponentially
(`NX_BACKOFF_MIN_S` to `NX_BACKOFF_MAX_S`). On SIGTERM it finishes in-flight tasks within
`NX_SHUTDOWN_GRACE_S`.

## Run locally

```sh
cd worker
python -m venv .venv && . .venv/bin/activate
pip install -r requirements.txt
playwright install chromium
cp .env.example .env   # set NX_HUB_URL and NX_WORKER_TOKEN
set -a; . ./.env; set +a
python -m nx_worker
```

## Docker

```sh
docker build -t nx-worker worker/
docker run -d --name nx-worker --restart unless-stopped \
  --env-file worker/.env -v nx-worker-data:/data nx-worker
```

The image is `python:3.11-slim` plus Chromium; keep `NX_MAX_CONCURRENCY` low (1-2) on a
small VPS, since each browser task uses a few hundred MB. Cron jobs persist in the SQLite
file at `NX_CRON_DB` (`/data/nx_cron.db` in the image).

See `.env.example` for all settings.
