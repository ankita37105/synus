---
name: price-and-competitor-tracking
description: "Track competitor prices and stock on a schedule, keep history in SQLite and alert on changes. Use when the user wants price monitoring or pricing research."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [ecommerce, pricing, competitor, price-monitoring, scraping, sqlite, json-ld, alerts]
    related_skills: [web-scraping-respectful, scheduled-job-design, competitor-research, charts-and-visualization, market-data-research]
---

# Price and competitor tracking

Use when the user wants to know what competitors charge, get alerted on price or stock changes, or compare their own pricing against the market. Output is data and a report; changing the user's own store prices is a separate, approved step.

## 1. Inputs to ask for
- The user's products (SKU, own price, cost if they want margin checks) and 3-10 competitors.
- Exact competitor product URLs per SKU, or permission to find them. Confirm each match is the same item, size and pack count.
- Frequency (daily is plenty; never more often than hourly), alert channel (Telegram/Discord bot or emailed report) and threshold (any change, or >= 5%).

## 2. Source order (cheapest and most polite first)
1. Official APIs and feeds: marketplace product APIs, affiliate or merchant feeds the user has access to.
2. Structured data on the page: JSON-LD `Product.offers.price`, `itemprop="price"`, `og:price:amount`. Stable and light; this is what the bundled script reads by default.
3. A CSS selector on static HTML (`beautifulsoup4`).
4. Headless browser (Playwright) only for JS-rendered prices, with the same rate limits (see `web-scraping-respectful`).

## 3. Procedure
```bash
mkdir -p ~/synus/projects/<slug>/prices && cd ~/synus/projects/<slug>/prices
cp <this-skill-dir>/scripts/price_watch.py .
printf 'sku,competitor,url,selector\nMUG-01,acme,https://acme.example/products/mug,\nMUG-01,bobs,https://bobs.example/mug-350ml,span.price--current\n' > watchlist.csv
uv venv -q && uv pip install -q beautifulsoup4    # only needed if a row uses a selector
.venv/bin/python price_watch.py --watchlist watchlist.csv --db prices.sqlite --delay 5 --report changes.csv
```
1. First run: every row should print `ok`. Fix `no-price-found` rows with a selector or drop them. Drop `robots-disallowed` rows; never work around them.
2. Schedule it (`scheduled-job-design`): a self-contained job that runs the command above, appends output to `~/synus/logs/<slug>-prices.log`, and if `changes.csv` has data rows, sends a short alert such as `MUG-01 at bobs: 14.00 -> 12.50 (-10.7%)`. Also alert when a URL returns `no-price-found` or `error:` twice in a row (selector broke).
3. Weekly report to `~/synus/outputs/<slug>/price-report-<date>.md` plus a chart (`charts-and-visualization`):
   ```bash
   command -v sqlite3 >/dev/null || sudo apt-get install -y sqlite3   # ask first; not installed by default on Ubuntu
   sqlite3 -header -csv prices.sqlite "SELECT sku, competitor, MIN(price) AS min, MAX(price) AS max, COUNT(*) AS checks
     FROM prices WHERE ts >= date('now','-7 day') AND price IS NOT NULL GROUP BY url ORDER BY sku;"
   ```
   Include own price vs competitor min/median, position (cheapest / middle / premium), stock-outs, and data gaps.
4. Pricing suggestions are optional and must show the math (margin = (price - cost) / price) and the assumptions behind them.

## 4. Definition of done
- Every watched URL produced a price on the first run, or was removed with a stated reason.
- Job scheduled and survived one unattended run (check the log and the DB row count); alert path tested once.
- Report lists the source and timestamp of each price, and states currency and whether tax/shipping is included.

## 5. Pitfalls
- Comparing non-identical items (pack size, variant, refurbished vs new, shipping excluded). Normalize to unit price when needed.
- Currency, locale and VAT differences; geo- or login-dependent prices; prices only shown in the cart.
- JSON-LD may hold the list price while the page shows a sale price, or the reverse. Spot-check a few against the live page.
- Selectors break silently after redesigns; that is why the twice-in-a-row alert exists.

## 6. Safety and legal limits
- Respect robots.txt and site terms. If a site's terms forbid automated access, skip it and tell the user. Keep a low rate (>= 5 s per host), identify the bot, cache, and never bypass CAPTCHAs, paywalls or logins.
- Do not log in to competitor sites or use the user's vault credentials there.
- Collect prices and product data only; no personal data about competitor staff or customers.
- Never change the user's live store prices automatically; propose changes and ask. Agreeing or coordinating prices with competitors is illegal in most jurisdictions; this skill is for independent monitoring only. Pricing output is informational, not financial advice.
