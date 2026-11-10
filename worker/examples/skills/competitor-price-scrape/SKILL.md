---
name: competitor-price-scrape
description: Scrape product prices from competitor pages and report a normalised price table with changes versus previous values supplied in the task.
tools: browser_scrape, browser_navigate, exec_python
---
# competitor-price-scrape

Collect current prices for a list of competitor product pages.

## Inputs (from the task prompt)

- `targets`: list of `{label, url, price_selector}`. If a `price_selector` is missing, find one with `browser_navigate`.
- `previous` (optional): `{label: price}` from the last run, used to compute changes.

## Steps

1. For each target, call `browser_scrape` with `url`, `selector` set to `price_selector`, `extract` = `text`, `limit` = 3.
2. If `count` is 0 or `items` is empty, call `browser_navigate` on the same URL, read the `text`, and look for a currency amount near the product title. Mark the row `selector_stale` so a human can fix the selector.
3. Pass all raw price strings to `exec_python` as one JSON document on stdin. The code parses each string to a number (strip currency symbols and thousands separators, treat a comma as the decimal mark only when exactly two digits follow it), prints the parsed price and currency, and, when `previous` is present, the absolute and percent change.
4. Do not retry a failed page more than once. Record the `error` text from the tool result and move on.
5. Respond with a Markdown table (`label | url | price | currency | change | status`) and one summary line: how many rows succeeded, how many changed, which moved by 5% or more.

## Rules

- Only visit the URLs listed in the task. Do not follow links to other sites.
- `browser_*` tools refuse private and loopback addresses; report that as `blocked`, do not work around it.
- Never invent a price. A row with no parsable price has status `failed`.
- Tool state does not persist between runs: results are returned to the hub, and the next scheduled run must be given `previous` in its task prompt.
