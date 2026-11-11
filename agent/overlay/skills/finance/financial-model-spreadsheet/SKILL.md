---
name: financial-model-spreadsheet
description: "Build a formula-driven xlsx model (revenue, P&L, cash flow, scenarios). Use for startup forecasts, pricing or business cases."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [finance, financial-model, spreadsheet, xlsx, openpyxl, forecast, scenarios, saas]
    related_skills: [docx-pdf-xlsx-generation, data-analysis-python, charts-and-visualization, market-data-research]
---

# Financial model spreadsheet

Use when the user wants a forecast, budget plan, unit economics, break-even, fundraising or business-case model they can open and change in Excel/LibreOffice/Google Sheets. The deliverable is a live model: every output is a formula tied to clearly marked inputs. Projections are illustrative, not financial advice.

## 1. Ask for (then fill gaps with labelled assumptions)
- Purpose and audience (own planning, investor deck, bank loan), horizon (default 36 months monthly + yearly rollup), currency, start month.
- Business model: revenue drivers (customers x price, units x price, seats, usage, take rate), pricing tiers, churn/retention, sales capacity or marketing spend -> CAC.
- Costs: COGS % or per unit, salaries (headcount plan with start months), rent, tools, marketing; payment terms (DSO/DPO), capex, tax rate if known.
- Starting cash, existing debt or planned raise.
- Scenarios wanted (default Base / Downside / Upside).
Anything not given: pick a sourced or clearly conservative default, put it in the Inputs sheet with a note "assumption - confirm", and list it in the summary.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P ~/synus/outputs/<slug> && cd $P
git init -q && uv init --no-readme -q && uv add openpyxl
command -v soffice || echo "no LibreOffice: formulas cannot be recalculated locally (sudo apt install libreoffice-calc-nogui, ask first)"
```
Write the model with a Python build script (`build_model.py`) committed to git, so changes are reproducible. Do not hand-edit the generated file.

## 3. Structure (one sheet each, in this order)
1. `Cover`: title, version, date, author, what the model answers, colour legend, scenario selector cell.
2. `Inputs`: all assumptions, one per row: name, value per scenario (columns Base/Downside/Upside), unit, source/note. Inputs in blue font on light yellow fill; nothing else is typed anywhere.
3. `Revenue`: driver build by month (new customers, churned, active, ARPU, MRR/revenue).
4. `Costs`: COGS, headcount plan (role, start month, salary, on-cost %), opex lines.
5. `P&L`: revenue, COGS, gross profit and margin, opex, EBITDA, depreciation, EBIT, tax, net income.
6. `CashFlow`: net income, working-capital change (from DSO/DPO), capex, financing, opening/closing cash, months of runway.
7. `Summary`: yearly rollup, KPIs (gross margin, burn, runway, break-even month, LTV/CAC, payback), one chart (cash balance and revenue), scenario comparison.
8. `Checks`: balance and sanity checks that should all read 0 or TRUE.

Conventions: time runs left to right, one column per month, same columns on every sheet; row labels in column A, units in B; scenario values chosen with `=INDEX(Inputs!C5:E5, Cover!$C$4)` or `CHOOSE`; define names for key inputs (`openpyxl.workbook.defined_name.DefinedName`) where it helps readability. Black font = formulas, green = links to other sheets.

## 4. Build procedure
1. Write inputs and labels first, then formulas row by row with openpyxl (`ws.cell(row, col, "=Revenue!D12*(1-Inputs!$C$9)")`). Use absolute refs for inputs, relative for time.
2. Formats: `#,##0;(#,##0)` for currency, `0.0%` for rates, freeze panes at B2/C2, column widths set, print area and landscape for the Summary.
3. Add a chart with `openpyxl.chart.LineChart` on Summary referencing formula cells.
4. Recalculate and read values back to verify (openpyxl does not compute formulas):
   ```bash
   soffice --headless --convert-to xlsx --outdir /tmp/recalc model.xlsx
   python3 -c "import openpyxl;wb=openpyxl.load_workbook('/tmp/recalc/model.xlsx',data_only=True);print([c.value for c in wb['Checks']['B']])"
   ```
   Scan every sheet for `#REF!`, `#DIV/0!`, `#VALUE!`, `#NAME?` in the recalculated copy. Fix and rebuild until clean.
5. Cross-check 2-3 numbers independently in Python (e.g. month-12 MRR, year-1 net income) and confirm they match the sheet.
6. Switch the scenario selector to each scenario and confirm outputs move in the expected direction (Downside runway shorter, etc.).
7. Deliver `~/synus/outputs/<slug>/<slug>-model-v<N>.xlsx` plus a short summary: key outputs per scenario, the 5 assumptions the result is most sensitive to (vary each +/-20% and report the change in ending cash or break-even month), and the list of unconfirmed assumptions.

## Quality bar / done
- Zero hard-coded numbers outside `Inputs` (check: in the build script, every formula cell references cells; grep for numeric literals in formulas other than 0/1/12).
- Checks sheet all zero/TRUE; no Excel error values after recalculation; opens in LibreOffice without repair prompts.
- Cash flow closing cash equals next month opening cash; P&L net income flows into cash flow; yearly totals equal sum of months.
- Every input has a unit and a source or "assumption" note.

## Pitfalls
- openpyxl writes formulas but cached values are empty until opened and recalculated; viewers that do not recalc (some previewers) show blanks. Deliver the recalculated copy if the user will preview it in a browser.
- Use English function names and comma separators in openpyxl formulas regardless of locale.
- Circular references (interest on cash balance): avoid, or use prior-month balance.
- Mixing monthly and annual rates: convert churn and growth explicitly (`(1+annual)^(1/12)-1`).
- Merged cells and colour-only meaning break accessibility and sorting; keep the legend.

## Safety
- Clearly label projections as estimates; never present the model as a guarantee or as investment, tax or legal advice. Suggest a qualified accountant or advisor for fundraising, tax or lending decisions.
- Confidential business data stays in the project directory (mode 600 for source data); ask before uploading the model anywhere (Google Drive, email, public link).
- Market or benchmark numbers used as inputs must come from cited public sources (see `market-data-research`); do not fabricate benchmarks.
