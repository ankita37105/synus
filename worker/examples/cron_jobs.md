# Example cron registrations

These register the example skills with the worker's `cron_schedule` tool
(`worker/nx_worker/tools/cron.py`). Each call takes `name`, `schedule` and `task`.

- `schedule` is a 5-field crontab string, `{"cron": "..."}`, or `{"interval_seconds": N}` (minimum 10).
- Crontab expressions are evaluated in the scheduler's timezone, which is the worker host's local zone. The Docker image will usually be UTC, so write times in UTC.
- When a job fires, the worker's task runner receives `{"job_id", "name", "task"}`. The `task` payload is free-form; these examples use `{"prompt": "..."}` as the tool's own schema suggests, and name the skill in the prompt so the agent calls `skill_load`.
- Jobs persist in SQLite (`NX_CRON_DB`) and are restored on restart. Limit: `NX_CRON_MAX_JOBS` (default 100).

## 1. Daily competitor price scrape, 06:00 UTC

```json
{
  "name": "competitor-prices-daily",
  "schedule": "0 6 * * *",
  "task": {
    "prompt": "Load the skill competitor-price-scrape and follow it. targets: [{\"label\": \"Acme Widget\", \"url\": \"https://example.com/products/widget\", \"price_selector\": \".price\"}, {\"label\": \"Globex Widget\", \"url\": \"https://example.org/shop/widget\", \"price_selector\": \"span[itemprop=price]\"}]. previous: {\"Acme Widget\": 19.99, \"Globex Widget\": 21.50}"
  }
}
```

The worker keeps no result history between runs. To compare day over day, update
`previous` by cancelling and re-registering the job, or store results on the hub side.
Replace the example URLs and selectors with real ones.

## 2. Morning summary, weekdays 07:30 UTC

```json
{
  "name": "morning-summary-weekdays",
  "schedule": "30 7 * * 1-5",
  "task": {
    "prompt": "Load the skill morning-summary and follow it. sources: [{\"name\": \"Hacker News\", \"url\": \"https://news.ycombinator.com/\", \"selector\": \".titleline > a\"}, {\"name\": \"Lobsters\", \"url\": \"https://lobste.rs/\", \"selector\": \".u-url\"}]. max_per_source: 5. topics: [\"golang\", \"sqlite\", \"android\"]"
  }
}
```

## 3. Site health check every 10 minutes

```json
{
  "name": "site-health",
  "schedule": {"interval_seconds": 600},
  "task": {
    "prompt": "Load the skill site-health-check and follow it. checks: [{\"url\": \"https://example.com/\", \"expect\": \"Example Domain\"}]"
  }
}
```

## 4. Weekly link audit, Mondays 03:00 UTC

```json
{
  "name": "link-audit-weekly",
  "schedule": {"cron": "0 3 * * 1"},
  "task": {
    "prompt": "Load the skill weekly-link-audit and follow it. page: https://example.com/docs/. max_links: 100"
  }
}
```

## Managing jobs

```json
{"tool": "cron_list", "args": {}}
{"tool": "cron_run_now", "args": {"job_id": "<id from cron_schedule or cron_list>"}}
{"tool": "cron_cancel", "args": {"job_id": "<id>"}}
```

## Registering from Python

The same call through the tool registry (run from `worker/` with dependencies
installed; `cron_schedule` needs a running event loop and `apscheduler`):

```python
import asyncio
from nx_worker.tools import dispatch

async def main():
    out = await dispatch("cron_schedule", {
        "name": "morning-summary-weekdays",
        "schedule": "30 7 * * 1-5",
        "task": {"prompt": "Load the skill morning-summary and follow it. ..."},
    })
    print(out)  # {"job": {...}, "ok": True}

asyncio.run(main())
```

A job registered from a one-off process like this is written to `NX_CRON_DB`, but it
only fires while a worker process using the same database file is running.
