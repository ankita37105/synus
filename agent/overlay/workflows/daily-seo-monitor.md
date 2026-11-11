# Workflow: daily SEO monitor

**Purpose:** catch SEO regressions and track progress on a site the user owns; report only what changed.
**Skills:** technical-seo-audit, keyword-research, monitoring, progress-reporting.
**Trigger:** scheduled, daily (e.g. `0 7 * * *` in the user's time zone).

## Inputs
Site URL, 5-20 priority URLs, 5-20 tracked keywords (optional), report destination (Synus inbox). Baseline stored in `~/synus/projects/<slug>-seo/baseline.json`.

## Steps
1. Fetch `robots.txt` and `sitemap.xml`; compare with yesterday (new/removed URLs, accidental `Disallow: /`, noindex).
2. Run `technical-seo-audit/scripts/audit_page.py` over priority URLs plus a rotating sample of 20 sitemap URLs; append JSONL to `data/YYYY-MM-DD.jsonl`.
3. Diff against the baseline/yesterday: status code changes, title/meta/H1/canonical changes, new noindex, load time jumps over 50%, missing schema, broken internal links.
4. Check HTTPS expiry (alert under 14 days) and the home page status.
5. Rankings (only if a data source exists: Search Console export, a rank API in the vault, or manual SERP spot checks at low rate): record positions for tracked keywords; flag moves of 5 or more.
6. Write `reports/YYYY-MM-DD.md` with findings; update the baseline only for intended changes.

## Job prompt (use when registering the schedule; attach skills above)
"Run the daily SEO check for <site> following overlay/workflows/daily-seo-monitor.md. Work in ~/synus/projects/<slug>-seo. Compare with the previous run. If nothing important changed, reply with one line: 'SEO ok, N pages checked.' If something regressed, list each issue with URL, what changed, likely cause and a recommended fix, ordered by severity. Do not modify the website. No secrets in output."

## Quality bar
No false alarms from single timeouts (retry); alerts include evidence (before/after); never changes the live site without approval; data retained 90 days then pruned.

## Report
Normally one line. On issues: severity-ordered list, then "what I need from you".
