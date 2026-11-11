---
name: budget-trip-planner
description: "Plan a trip to a budget: sourced cost estimates per category, per day and per person, a buffer, and ways to cut cost."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [travel, budget, trip-planning, cost-estimate, currency, csv, spreadsheet]
    related_skills: [itinerary-builder, visa-and-document-checklist, personal-budget-analysis, price-and-competitor-tracking, web-research-report, docx-pdf-xlsx-generation]
---

# Budget trip planner

Use when the user asks "how much will this trip cost", "plan a trip for under X", or wants to compare destinations or dates by cost. Produces a cost sheet with a source for every number, a total with buffer, and concrete savings options. Informational only: prices are estimates that change; this is not financial advice.

## 1. Ask for (once, then proceed with sensible defaults)
- Origin, destination(s) or "suggest somewhere", dates or flexible window, number of days.
- Travellers (count, ages; kids often get discounts), home currency, total budget or per-person cap.
- Comfort level: hostel / mid-range / comfort; must-haves (private room, direct flight, checked bag).
- What is already booked and its price. Whether to include visas, insurance, vaccinations, home costs (pet sitting, airport parking).
Never ask for card numbers or booking-site passwords. If prices must be read from an account (for example loyalty fares), use a vault label per SYNUS.md section 5 and ask first.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{research,work} ~/synus/outputs/<slug>
cd $P && printf '# %s trip budget\n' "<slug>" > README.md; touch NOTES.md
python3 -c 'import openpyxl' 2>/dev/null || echo "openpyxl missing: sudo -n apt-get install -y python3-openpyxl (ask first) or uv add openpyxl"   # only for an .xlsx deliverable
```
Free sources: airline/rail/bus operator sites and Google Flights/Skyscanner pages viewed in the browser (no scraping of fare engines), Wikivoyage "Costs" sections, official transit fare pages, Numbeo cost-of-living pages (crowd-sourced: label as such), official attraction sites. Exchange rates: European Central Bank daily reference rates (free XML, no key):
```bash
curl -s https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml | grep -o "currency='[A-Z]*' rate='[0-9.]*'" | head
```
ECB rates are per 1 EUR; convert to "1 foreign = X home" before passing to the script. State the rate date.

## 3. Procedure
1. Build `work/costs.csv` with columns `category,item,amount,currency,unit,qty,status,source` (see the script docstring). Categories: Transport (long-haul), Local transport, Lodging, Food, Activities, Visa/fees, Insurance, SIM/data, Misc. Units: `trip`, `night`, `day`, `person`, `person_day`.
2. For each line find 2-3 real prices for the user's dates and comfort level; use the median, put the URL and access date in `source`. Mark `booked` / `quoted` / `estimate`.
3. Run the calculator:
   ```bash
   python3 <skill_dir>/scripts/trip_budget.py work/costs.csv --days 7 --nights 6 --people 2 --home EUR \
       --rate JPY=0.0061 --buffer 10 --budget 2500 --json work/summary.json
   ```
   Buffer: 10% default; 15-20% for long trips, volatile currencies or many unbooked items.
4. If over budget, produce ranked cuts with savings each: shift dates (midweek, shoulder season), nearby airports, overnight trains/buses instead of a night's lodging, rail passes vs point-to-point (do the math), apartments with kitchen for long stays, free walking tours/free museum days (cite them), fewer bases (each move costs transport and a half day).
5. For destination comparisons, run the script once per option and tabulate total and per-person-day.
6. Deliver to `~/synus/outputs/<slug>/`: `budget.xlsx` or `budget.md` (Summary, Cost lines with sources, Savings options, Assumptions incl. exchange rates and dates) plus `costs.csv`.
7. Price watching (only if asked): a scheduled job that re-checks a few specific quoted prices weekly and reports changes; respect site terms and rate limits (see `price-and-competitor-tracking`), never automate purchases.

## Definition of done
- Every cost line has an amount, currency, unit and source with access date; nothing is an unlabelled guess.
- Totals reproduce from `costs.csv` with the stated rates; per-person and per-day figures shown; buffer stated.
- Over/under budget is explicit, with at least 3 concrete savings options and their estimated effect when over.
- Assumptions (comfort level, exchange rate and date, what is excluded) listed in the deliverable.

## Pitfalls
- Fare prices move hourly and vary by search location and cookies; record the time and say prices are not guaranteed.
- Hidden costs: bags, seat fees, resort/city taxes per person per night, card foreign-transaction fees, ATM fees, tipping, airport transfers, visas/ETAs.
- Unit mistakes: per-room vs per-person lodging, per-person vs per-group tours. Check one line by hand.
- Mixing currencies without conversion; using a rate from months ago.
- Crowd-sourced cost data (Numbeo, blogs) is rough; prefer official or live prices for big items.

## Safety
- Never book, pay, place holds, or enter payment details. Present the options; the user books.
- Not financial advice; do not recommend credit products, loans or specific cards.
- Do not scrape fare engines against their terms; view pages normally and cite them.
- Never print vault secrets; refer to logins by label. Keep traveller names out of shared files.
