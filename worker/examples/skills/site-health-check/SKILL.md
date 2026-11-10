---
name: site-health-check
description: Check that a list of public pages load, contain an expected phrase and respond promptly; report details only when something is wrong.
tools: browser_navigate, browser_screenshot, exec_shell
---
# site-health-check

A cheap smoke test for your own public sites.

## Inputs (from the task prompt)

- `checks`: list of `{url, expect}` where `expect` is a phrase that must appear in the visible page text.

## Steps

1. For each check, call `browser_navigate` with `wait_until` = `load`.
2. Pass when `status` is below 400 and `text` contains `expect` (case-insensitive). Otherwise fail with the reason: `bad_status`, `missing_text`, or the tool `error`.
3. For each failure, call `browser_screenshot` with `width` 1280 and `height` 800 (viewport only) so the page state is captured. Report the byte count and the first 80 characters of page text; do not paste the base64 data.
4. Run `exec_shell` with `date -u +%FT%TZ` to stamp the report.
5. Reply with `OK <timestamp>: N/N pages healthy` when nothing failed. Otherwise reply with `ALERT <timestamp>` followed by one line per failing URL.

## Rules

- Public hosts only. The browser tools refuse private and loopback addresses, so internal services cannot be checked from this worker.
- A single transient failure is reported as a failure; do not retry silently, the next scheduled run is the retry.
