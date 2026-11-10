---
name: weekly-link-audit
description: Collect the links on one page, check them with a script, and list broken or redirected links.
tools: browser_scrape, exec_python
---
# weekly-link-audit

Find dead links on a single page (no site-wide crawl).

## Inputs (from the task prompt)

- `page`: the URL to audit.
- `max_links` (default 100, never above 200).

## Steps

1. Call `browser_scrape` with `url` = `page`, `extract` = `links`, `limit` = `max_links`.
2. Keep only `http` and `https` links and deduplicate by `href` with the fragment removed.
3. Call `exec_python` with the link list on stdin and `timeout` = 120. The script uses the standard library only (`urllib.request`, `concurrent.futures`, four workers): send a HEAD request with a 10 second timeout per link, fall back to GET on HTTP 405, and print JSON lines of `{url, status, final_url}` or `{url, error}`.
4. Classify: `2xx` ok; `3xx` where `final_url` differs from `url` redirected; `4xx` and `5xx` broken; errors unreachable.
5. Output `## Broken` (status or error plus link text), `## Redirected` (old to new), and a one-line count summary. Omit empty sections.

## Rules

- Do not request more than `max_links` URLs and do not recurse into the linked pages.
- Skip links whose host is a private or loopback address; list them under `## Skipped`.
- On a 429 response record the link as `rate_limited` and do not retry it.
