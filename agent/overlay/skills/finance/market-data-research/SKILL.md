---
name: market-data-research
description: "Analyse public market and economic data into a sourced report. Use for company, sector or macro research; never investment advice."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [finance, market-data, sec-edgar, fred, stocks, macro, research, pandas]
    related_skills: [web-research-report, source-verification, data-analysis-python, charts-and-visualization, financial-model-spreadsheet]
---

# Market data research

Use when the user wants facts and analysis from public financial data: a company's reported financials, price history and returns, sector comparison, macro indicators (rates, inflation, FX), or a market sizing input. Output is informational research with sources. You are not a licensed financial advisor: never tell the user to buy, sell or hold anything, never give price targets, and never place trades.

## 1. Ask for
- The question in one sentence (e.g. "How have the 5 largest EU listed airlines' margins changed since 2019?"), entities (tickers, CIK, country), period, frequency, currency.
- Output: short brief (default), data workbook, charts, or recurring update.
- Any data sources the user already pays for. If one needs an API key, it must be in the Env vault (SYNUS.md section 5); reference it by label only.

## 2. Free public sources (prefer official ones)
| Need | Source | Access |
|---|---|---|
| US company filings, XBRL financials | SEC EDGAR | `https://data.sec.gov/api/xbrl/companyfacts/CIK##########.json`, `.../submissions/CIK##########.json`. Must send a `User-Agent: <app name> <contact email>` header; max 10 req/s. |
| Macro series (rates, CPI, GDP, FX) | FRED (St. Louis Fed) | CSV without key: `https://fred.stlouisfed.org/graph/fredgraph.csv?id=CPIAUCSL`; API needs a free key. |
| EU/other macro | ECB Data Portal, Eurostat, World Bank, IMF, OECD | Public REST/CSV APIs (`uv add sdmx1`, imported as `sdmx`, or plain `requests`); World Bank: `uv add wbgapi`. |
| Daily prices (EOD) | Stooq CSV (`https://stooq.com/q/d/l/?s=aapl.us&i=d`), exchange sites | Check terms; for personal research only. |
| Prices via library | `yfinance` (`uv add yfinance`) | Unofficial Yahoo endpoints: may break or be rate limited; Yahoo terms allow personal use only. Do not redistribute data. |
| Crypto | Exchange public APIs or CoinGecko free tier | Respect rate limits. |
| Company context | Annual reports / investor relations pages | Read and cite; do not scrape behind logins or paywalls. |

## 3. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug> && cd $P
git init -q && uv init --no-readme -q && uv add pandas requests matplotlib openpyxl
```

## 4. Procedure
1. Plan: list each metric, its exact definition (e.g. "operating margin = OperatingIncomeLoss / Revenues, annual 10-K"), source, and frequency in `NOTES.md` before fetching.
2. Fetch with polite code: set a descriptive User-Agent, cache raw responses to `raw/` with the fetch date in the filename, sleep between calls, retry with backoff on 429/5xx, never hammer. Example (EDGAR):
   ```python
   import requests, json, pathlib, time
   H = {"User-Agent": "Synus research <user-contact@example.com>"}   # ask the user for a contact email
   cik = requests.get("https://www.sec.gov/files/company_tickers.json", headers=H).json()
   cik = {v["ticker"]: f'{v["cik_str"]:010d}' for v in cik.values()}["AAPL"]
   facts = requests.get(f"https://data.sec.gov/api/xbrl/companyfacts/CIK{cik}.json", headers=H).json()
   pathlib.Path("raw/aapl_facts.json").write_text(json.dumps(facts)); time.sleep(0.2)
   rev = [x for x in facts["facts"]["us-gaap"]["Revenues"]["units"]["USD"] if x.get("form") == "10-K" and x.get("fp") == "FY"]
   ```
   XBRL tags vary by company (`Revenues` vs `RevenueFromContractWithCustomerExcludingAssessedTax`); check which exist and dedupe by `end` date and latest `filed`.
3. Clean in pandas: consistent dates and units, currency conversion with a named FX series and date, inflation adjustment only when stated. Keep a tidy long table `work/data.csv` (`entity, metric, period_end, value, unit, source_url, retrieved`).
4. Analyse: growth rates (CAGR), margins, returns (use adjusted close for total-return approximations and say so), volatility, drawdowns, correlations, peer comparisons. State the period and method for every number.
5. Verify: cross-check at least one figure per entity against the primary document (10-K/annual report page) and note the match. Flag restatements and data gaps.
6. Charts (`charts-and-visualization`): indexed-to-100 lines for comparing prices, bars for annual metrics, source line under every chart.
7. Report `~/synus/outputs/<slug>/report.md` (and PDF if asked): key findings (numbers with units, period and source), method, data table, limitations, and the disclaimer below. Attach `data.xlsx` with the tidy data and a Sources sheet.
8. Recurring updates (if asked): a scheduled job that re-fetches only new data, appends, regenerates charts and summarizes what changed. No alerts phrased as trading signals.

## Quality bar / done
- Every number in the report has source URL, retrieval date, period and unit; at least one figure per entity verified against the primary filing.
- Raw responses cached so results are reproducible; script re-runs cleanly.
- Limitations section covers survivorship bias, missing data, unofficial sources, currency/inflation choices.
- Report ends with: "For information only; not investment, tax or legal advice. Consult a licensed professional before making financial decisions."

## Pitfalls
- Past performance is not predictive; avoid language like "will rise", "undervalued", "buy". Describe, do not recommend.
- Mixing nominal and real, local and USD, calendar and fiscal years.
- Unadjusted prices across splits/dividends; ticker changes and delistings (survivorship bias).
- yfinance and similar wrappers silently returning partial data; check row counts and date ranges.
- LLM memory is not a data source: never fill in a figure you did not fetch; mark it missing.

## Safety and legal limits
- Public data only. Respect each site's terms of use and robots.txt; no scraping behind logins or paywalls, no circumventing rate limits or bot protection, no redistribution of licensed data.
- No investment advice, recommendations, price targets or portfolio allocation for the user; no trade execution or broker logins, even if asked; suggest a licensed advisor.
- No use of material non-public information, no market manipulation content, no publishing "signals" or posting research publicly without the user's explicit approval.
- API keys by vault label only; never print them or put them in URLs that get logged (use headers or env vars where the API allows).
