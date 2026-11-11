---
name: personal-budget-analysis
description: "Categorize bank/card CSV exports into a monthly budget report with trends and savings ideas. Use when asked where money goes."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [finance, budget, personal-finance, csv, pandas, spending, savings]
    related_skills: [data-analysis-python, charts-and-visualization, docx-pdf-xlsx-generation, invoice-and-bookkeeping-automation]
---

# Personal budget analysis

Use when the user uploads bank, card or wallet exports (CSV/xlsx/OFX) and wants to know where money goes, set a budget, or track it monthly. Informational only: you are not a licensed financial advisor; say so in the report.

## 1. Ask for (once, then proceed with sensible defaults)
- Export files and which account each is (checking, credit card, cash). Date range wanted.
- Currency, and whether amounts are signed (debits negative) or split into debit/credit columns.
- Net monthly income (or let you infer it from deposits), fixed bills, and any savings goal.
- Category preferences (default list below) and transfers to ignore (card payments, moves between own accounts).
Never ask for online banking logins. If an export must be downloaded from a site, use a vault label per SYNUS.md section 5 and the `website-login-with-vault-credentials` skill, and ask first.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug>
cp <uploads> $P/raw/ && chmod 600 $P/raw/*        # bank data is personal: keep it private
cd $P && uv init --no-readme -q && uv add pandas openpyxl matplotlib   # or: python3 -m pip install --user pandas openpyxl matplotlib
```
OFX/QFX: `uv add ofxparse`. PDF statements: try `pdftotext -layout` (apt `poppler-utils`) or `uv add pdfplumber`; check totals against the statement after parsing.

## 3. Procedure
1. Inspect each file: `head -5 raw/*.csv`, detect delimiter, decimal comma, date format, encoding (`file -i`). Do not guess silently; print 5 parsed rows and the column mapping.
2. Normalize to one table: `date, account, description, amount (signed, expense < 0), currency, source_file`. Strip whitespace, upper-case descriptions for matching.
3. Remove duplicates (same date+amount+description across overlapping exports) and internal transfers (card payment from checking matches card credit). List what was removed.
4. Categorize with an editable rules file `work/rules.csv` (`pattern,category`, regex, first match wins). Start with the bundled script, then refine rules until "Uncategorized" is under ~5% of spend:
   ```bash
   python3 <skill_dir>/scripts/budget_summary.py raw/*.csv --rules work/rules.csv --out work/
   ```
   Columns are auto-detected (date, description, amount or debit+credit); override with `--date-col --desc-col --amount-col --debit-col --credit-col --date-format`, and pass `--decimal-comma` / `--flip-sign` per file as needed. The script writes `transactions_categorized.csv`, `monthly_by_category.csv`, `rules.csv` template if missing, and prints a summary. Use pandas directly for anything it does not cover.
5. Analyse: monthly income vs spend, savings rate, top categories and merchants, month-over-month changes, recurring charges/subscriptions (same merchant, similar amount, ~30-day spacing), unusual one-offs (> 2x the category median).
6. Budget: propose limits per category from the 3-month median, adjusted toward the user's goal (e.g. 50/30/20 needs/wants/savings as a starting point, not a rule).
7. Charts (`charts-and-visualization`): monthly stacked bar by category, income vs spend line. Honest axes, zero baseline for bars.
8. Deliver `~/synus/outputs/<slug>/budget-<YYYY-MM>.xlsx` (sheets: Summary, Monthly, Transactions, Rules) and a short `report.md`/PDF: 5-8 findings, each with a number, plus 3 concrete savings ideas with estimated monthly impact.
9. Recurring tracking (if asked): a scheduled job that ingests new files dropped in `raw/` monthly and appends to the workbook; job prompt must be self-contained.

## Default categories
Housing, Utilities, Groceries, Dining, Transport, Fuel, Health, Insurance, Subscriptions, Shopping, Travel, Entertainment, Education, Kids, Gifts/Donations, Fees/Interest, Taxes, Income, Transfers, Uncategorized.

## Quality bar / done
- Parsed row count per file and total matches the source; sum of amounts per account matches the statement's net change (or explain the gap).
- No transfer double-counted; uncategorized spend under 5% or listed for the user to classify.
- Every finding in the report traceable to a sheet; currency shown on every amount.
- Rules file saved so next month reuses it.

## Pitfalls
- Sign conventions differ per bank (credit cards often show purchases positive). Normalize per file.
- Decimal commas and thousands separators (`1.234,56`); dates `DD/MM` vs `MM/DD` - check a day > 12.
- Refunds are negative expenses, not income. Pending transactions duplicate later posted ones.
- Multi-currency: convert with a stated rate and date, or report per currency.

## Safety
- Financial data is sensitive: files mode 600, never in public repos or URLs, do not paste full account numbers into reports (mask to last 4).
- No investment, tax or credit advice beyond general information; recommend a qualified professional for decisions that matter.
- Never move money, pay bills, or change bank settings. Ask before deleting any source file.
