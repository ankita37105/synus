# Workflow: weekly competitor digest

**Purpose:** a short weekly digest of what competitors changed: pricing, features, messaging, content, hiring signals.
**Skills:** competitor-research, price-and-competitor-tracking, web-scraping-respectful, source-verification, scheduled-job-design, progress-reporting.
**Trigger:** scheduled weekly (e.g. `0 8 * * 1`, user's time zone). Set up on demand first, then register with `cronjob_manage`.

## Inputs
Your product in one line; 3-8 competitors with homepage and pricing URLs; pages to watch (pricing, changelog, blog, careers); what matters (price, features, positioning); delivery (Synus inbox; email only if the user approves). State lives in `~/synus/projects/<slug>-competitors/`.

## Setup (once)
1. Create the project with `competitors.json` (name, URLs, notes). Check `robots.txt` for each site with `web-scraping-respectful`; skip pages that disallow access.
2. Take a baseline snapshot into `snapshots/YYYY-MM-DD/` (text extracts, price values); use `price_watch.py` from `price-and-competitor-tracking` for prices.
3. Dry-run the digest once and show the user the format, then register the cron job.

## Steps per run
1. Fetch each watched page at low rate (one request per page, identifiable user agent); retry once on failure.
2. Diff against last week's snapshot: price changes, new or removed plans, new features or changelog entries, headline and positioning changes, new blog posts, job posting counts.
3. Verify each change by reopening the page; capture the quote or number and the URL (`source-verification`).
4. Write `reports/YYYY-MM-DD.md` ordered by impact, with "so what" and a suggested response. Save the new snapshot; keep 12 weeks.

## Job prompt (attach the skills above)
"Run the weekly competitor digest per overlay/workflows/weekly-competitor-digest.md in ~/synus/projects/<slug>-competitors. Compare with last week's snapshot. If nothing meaningful changed, reply 'No competitor changes this week, N pages checked.' Otherwise give at most 10 items, each with competitor, what changed (before and after), URL, why it matters and a suggested action. Respect robots.txt and rate limits. Do not contact anyone or change anything. No secrets in output."

## Checkpoints (stop and ask)
- Before scraping anything robots.txt disallows or anything behind a login.
- Before sending the digest by email or to anyone besides the user.
- Before going past 8 competitors (cost and load).
- Before registering the cron job (confirm schedule and delivery).

## Definition of done
Cron job registered and test-run once; baseline stored; first digest delivered; failures (layout changed, blocked) are reported, not silently skipped.

## Report
Weekly: the digest. Setup: job id and schedule, competitors covered, pages skipped and why.
