---
name: rental-yield-calculator
description: "Compute gross/net rental yield, cap rate, cash flow, cash-on-cash, DSCR and IRR for a rental property, with sensitivity. Not financial advice."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [real-estate, rental, yield, cap-rate, cash-flow, mortgage, irr, investment]
    related_skills: [comparable-market-analysis, financial-model-spreadsheet, docx-pdf-xlsx-generation, charts-and-visualization]
---

# Rental yield calculator

Use when the user asks whether a rental property "pays", wants yields or cash flow for one or several properties, or wants to compare buy-to-let options. Informational only: you are not a licensed financial, tax or mortgage advisor; say so in every report.

## 1. Ask for (defaults in brackets; state any default you use)
- Purchase price, buying costs (transfer tax/stamp duty, legal, survey) [3-8% of price, say so], upfront renovation/furnishing.
- Rent per month at full occupancy. Short-term lets: nightly rate and occupancy per month instead.
- Vacancy [8.3% = 1 month/year], management fee [8-12% of rent if managed], maintenance [5-10% of rent], fixed annual costs (insurance, property tax/council tax, HOA/service charge, ground rent, owner-paid utilities, licensing).
- Financing: cash or mortgage; deposit %, rate, term, repayment or interest-only, lender fees.
- Hold period [10 years], rent growth [2%], cost growth [2%], value growth [2%], selling costs [3%] for IRR.
- Currency and country. Figures are pre-tax unless the user supplies their tax treatment.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/work ~/synus/outputs/<slug>
python3 <skill_dir>/scripts/rental_yield.py --help     # stdlib only, Python 3.10+
(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q openpyxl matplotlib   # only if an xlsx or chart is wanted
# Ubuntu 24.04 blocks system pip (PEP 668). If uv is absent and venv creation fails, ask before `sudo -n apt-get install -y python3-venv`
```

## 3. Procedure
1. Write inputs to `$P/work/inputs.json` (object or array; keys are the script's options with `_` instead of `-`, e.g. `"vacancy_pct": 8.3`). Note the source of each number in NOTES.md.
2. Run:
   ```bash
   python3 <skill_dir>/scripts/rental_yield.py --price 250000 --rent 1400 --closing-pct 5 \
     --vacancy-pct 8.3 --mgmt-pct 10 --maint-pct 7 --fixed-annual 2400 \
     --deposit-pct 25 --rate 5.2 --term-years 25 --hold-years 10 --sensitivity
   python3 <skill_dir>/scripts/rental_yield.py --inputs $P/work/inputs.json --sensitivity --json > $P/work/results.json
   ```
   Definitions used: gross yield = annual rent / price; NOI = rent after vacancy - operating costs (no debt); net yield = NOI / (price + buying costs + renovation); cap rate = NOI / price; cash flow = NOI - debt service; cash-on-cash = cash flow / cash invested; DSCR = NOI / debt service; break-even occupancy = share of full rent needed to cover fixed costs and debt; IRR = yearly cash flows plus net sale proceeds minus loan balance at the end of the hold.
3. Sensitivity (`--sensitivity`): rent -10%, rate +1 pt, vacancy x2, costs +20%. Report which stress turns cash flow negative or DSCR below 1.25.
4. Hand check one property: monthly mortgage payment (`P*r/(1-(1+r)^-n)`) and gross yield must match the script to the cent.
5. Deliver `~/synus/outputs/<slug>/yield-report.md` (and an `.xlsx` via `financial-model-spreadsheet` if asked): inputs with sources, results table, sensitivity table, 3-5 plain findings, disclaimer. When comparing properties, use identical assumptions and one row each.

## Definition of done
- Every input shown with its source or marked "assumed"; currency on every amount.
- Hand check matches; script output saved in `$P/work/`.
- Base and stressed cash flow stated plainly (positive / negative, by how much per month).
- Disclaimer present; no "you should buy" wording.

## Pitfalls
- Gross vs net yield confusion: portals usually quote gross. Always label which.
- Cap rate ignores financing; cash-on-cash includes it. Do not mix them in comparisons.
- Interest-only loans flatter cash flow; show the balance still owed at the end.
- Missing vacancy, capex (roof, boiler, appliances) and re-letting fees overstates returns.
- Short-term lets: seasonality and local licensing caps; use monthly occupancy if known.
- Tax rules (interest relief limits, depreciation, rental income tax) change results a lot; keep it pre-tax unless told otherwise.

## Safety
- Not financial, tax or legal advice; recommend a qualified advisor or mortgage broker before any decision.
- Never apply for loans, make offers, pay deposits or contact agents/lenders without explicit approval.
- If data must come from a logged-in site, use a vault label per SYNUS.md section 5 and ask first; never print the secret.
- Keep the user's financial details in the project dir (mode 600), out of public outputs and repos.
