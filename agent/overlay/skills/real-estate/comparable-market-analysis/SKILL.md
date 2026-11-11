---
name: comparable-market-analysis
description: "Estimate a property's price or rent range from public comparable sales/listings with adjustments and a sourced CMA report. Not an appraisal."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [real-estate, cma, comparables, valuation, open-data, price-per-sqm, rent]
    related_skills: [rental-yield-calculator, property-listing-writer, web-research, data-analysis-python, charts-and-visualization]
---

# Comparable market analysis (CMA)

Use when the user wants a realistic asking price, offer range or market rent for a property, or wants to check if a listing is priced fairly. Output is an informational estimate from public data, not a formal appraisal or valuation; say so.

## 1. Ask for
- Subject property: address or area, type (flat, terraced, detached, condo, land), size (m2 or sq ft, and how measured), bedrooms, bathrooms, year built, condition (needs work / average / renovated), parking, outdoor space, floor, notable features or defects.
- Goal: sale price or monthly rent; buying, selling or refinancing context.
- Country/region (decides which public sources exist), currency, and any comps the user already has (agent emails, screenshots, CSVs).
- Search radius and time window [start 1 km / 0.5 mi and 12 months; widen only if fewer than 5 comps].

## 2. Public data sources (free; check terms before downloading)
- UK: HM Land Registry Price Paid Data (CSV, OGL licence) and its SPARQL/linked-data endpoint; EPC open data register for floor areas (free registration); ONS private rent statistics.
- US: county assessor/recorder open-data portals (often Socrata: `https://<portal>/resource/<id>.csv?$where=...`), FHFA HPI, Census ACS median rents (`api.census.gov`, free key).
- Ireland: Property Price Register (CSV). France: DVF "Demandes de valeurs foncieres" (data.gouv.fr). Netherlands/Germany/others: national statistics offices and city open-data portals.
- Asking prices/rents from portals: read only pages a human could see, respect robots.txt and terms, low request rate, no bulk scraping, no bypassing logins or CAPTCHAs. Asking prices are not sale prices; label them.
- Geocoding: OpenStreetMap Nominatim (max 1 request/s, custom User-Agent, cache results) for distances.

## 3. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug>
(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q pandas requests geopy matplotlib openpyxl csvkit
# Ubuntu 24.04 blocks system pip (PEP 668). If uv is absent and venv creation fails, ask before `sudo -n apt-get install -y python3-venv`
python3 <skill_dir>/scripts/comps.py --help      # stdlib-only scorer/adjuster
```
Large national files: filter while reading (`csvgrep`/`csvsql` from `csvkit`, or pandas `chunksize`) by postcode/ZIP prefix and date, keep only the slice in `raw/`.

## 4. Procedure
1. Pull candidate comps into `$P/work/comps_raw.csv`; keep a `source` and `url_or_ref` column for every row and record download date in NOTES.md.
2. Normalize to columns: `id,address,date,price,size,beds,baths,type,condition,lat,lon,source`. Convert size units; join floor area from another dataset (e.g. EPC) by address only when the match is unambiguous.
3. Filter: same property type, size within +-30%, sold/let within the window, exclude non-market transactions (family transfers, auctions of repossessions, bulk/portfolio sales, new-build premiums if subject is resale - flag rather than silently drop).
4. Score and adjust with the helper:
   ```bash
   python3 <skill_dir>/scripts/comps.py --subject $P/work/subject.json --comps $P/work/comps_clean.csv \
     --adjust-bed 0.03 --adjust-bath 0.02 --adjust-condition 0.05 --monthly-trend 0.002 --top 8 \
     --out $P/work/comps_scored.csv
   ```
   It computes distance (if lat/lon), similarity score, price per unit area, time-adjusts to today with the monthly trend, applies percentage adjustments for bed/bath/condition differences, drops IQR outliers, and prints a low / median / high range. Set the trend from a public house price index for the area, not a guess; adjustments are rough rules of thumb and must be stated.
5. Sanity checks: compare the median price per m2 with the regional index or official average; read the 3 closest comps manually; check at least 5 comps remain (else widen radius/time and say so).
6. Report `~/synus/outputs/<slug>/cma.md` (+ PDF/xlsx if asked): subject summary, map or distance table, comps table with sources and adjustments, range with the method, confidence (high/medium/low with why), and what would move the number (condition survey, exact floor area). Chart: price per m2 vs date scatter with the subject's estimate marked.

## Definition of done
- At least 5 comps (or an explicit low-confidence note), each with a source reference and date.
- Range, method, adjustments and index used all stated; numbers reproducible from `work/` files.
- Asking vs sold clearly labelled; currency and units on every figure.
- Disclaimer: not an appraisal, not financial advice.

## Pitfalls
- Mixing asking prices with completed sales; mixing gross internal and net areas.
- Registry lag: sales appear months later; recent market moves are under-represented.
- One outlier (portfolio sale, distressed sale) can skew a small sample; use the median.
- Leasehold vs freehold, ground rent, HOA fees, flood zones, school catchments shift value sharply; note them.
- Geocoding errors put comps in the wrong street; spot-check distances.

## Safety
- Public records contain owners' names: do not collect, store or report personal names of sellers/buyers; keep only property-level fields.
- Respect site terms, robots.txt and rate limits; never log in to scrape, never bypass access controls. If the user's own paid portal account is needed, use a vault label per SYNUS.md section 5 and ask first; never print the secret.
- Do not contact agents, owners or neighbours without the user's explicit approval.
- Informational estimate only; recommend a licensed appraiser/surveyor for lending, legal or tax purposes.
