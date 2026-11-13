---
name: csv-data-analysis
description: "Analyze an uploaded CSV or Excel spreadsheet: profile and clean the data, compute statistics, breakdowns and trends, find real insights, and deliver a short findings report plus a summary table (xlsx) and charts."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [data-analysis, csv, excel, spreadsheet, analyze, statistics, insights, data-analysis-python, xlsx, pivot, summary]
    related_skills: [charts-and-visualization, dataset-prep-and-cleaning, crm-data-cleanup-csv, personal-budget-analysis, docx-pdf-xlsx-generation]
---

# CSV / spreadsheet data analysis

Use when the user uploads (or links) a CSV, XLSX or tabular export and asks to "analyze", "summarize", "find insights", "what does this data say", compare groups, spot trends, or answer a specific question from the numbers.

The bar: every number you state is traceable to the data and the method is shown. A short, correct answer beats a long speculative one.

## 1. Frame the question (infer, ask only if blocking)
- What decision or question is this for? ("Which region is underperforming?", "Monthly revenue trend", "Who are top customers?"). If the user just says "analyze this", pick the 3-5 questions a manager would ask of this kind of data and say so.
- Which column is the main measure (revenue, count, score, duration) and which are dimensions (date, category, region, owner)?
- Time window and units (currency, timezone, fiscal year) if relevant.

## 2. Load and profile (always do this first)
Report a compact profile before any conclusions:
- Rows x columns, what one row represents (an order, a day, a customer).
- Per column: type (number / date / category / text / id), missing count, distinct count, and for numbers min / max / mean / median. For categories the top 5 values with counts.
- Data-quality flags: duplicate rows or ids, blank/placeholder values ("N/A", "-", 0 used as missing), mixed date formats, numbers stored as text ("1,234", "$5", "12%"), totals/subtotal rows inside the data, outliers that look like typos (one value 100x the rest), trailing summary rows.
- State every cleaning choice you make (e.g. "Dropped 3 blank rows and 1 'TOTAL' row; treated '-' as missing; parsed dates as DD/MM/YYYY because values like 23/04 exist"). Never silently drop or alter data.

## 3. Analyze (choose what fits the question)
- **Totals and shares**: sum/count per group, % of total, ranked descending. Check that group shares add to ~100%.
- **Central tendency and spread**: mean AND median (they differ when skewed), min/max, and when useful p25/p75 or standard deviation. Say which you used and why.
- **Trends over time**: aggregate to a sensible grain (day/week/month), period-over-period change (absolute and %), and note partial periods (a half-month at the end is not a drop).
- **Comparisons**: group A vs B on the same measure and same period; per-unit rates (revenue per customer, conversion %) instead of raw totals when group sizes differ.
- **Concentration**: top N share ("top 10 customers = 62% of revenue"), long tail.
- **Relationships**: if asked, correlation between two numeric columns, stated with strength and caveat (correlation is not causation, small samples are noisy).
- **Anomalies**: values far outside the usual range (e.g. beyond 1.5x IQR or 3 standard deviations), sudden jumps, missing periods.
- **Segment drill-down**: when a total moves, find which segments drove it (contribution to change).

Statistics guardrails: say the sample size behind every rate; do not claim significance without a test; with fewer than ~30 points per group call results "indicative"; don't average averages or percentages without weighting; percent change vs percentage-point change are different; division by zero groups are "n/a", not 0.

## 4. Insights, not just numbers
Each insight = finding + number + so-what. Example:
- Weak: "Region North revenue: 41,200."
- Strong: "North is the only region that shrank: revenue fell 18% Q2 to Q3 (50,300 to 41,200) while the other three grew 6-11%. Two of its top five accounts placed no Q3 orders. Worth checking those accounts first."
Rank insights by impact. Separate **facts** (from the data) from **hypotheses** (possible causes) and **recommendations**. Name what the data cannot tell you.

## 5. Deliverables
1. **Chat answer** (always): 1-line headline answer, 3-6 bullet insights with numbers, the data-quality notes, and the method in 2-3 lines.
2. **Summary table** as xlsx: one tidy table, header row first, one row per group/period, numeric cells as plain numbers (no currency symbols or thousands separators inside numbers; put units in the header, e.g. `Revenue (USD)`), percentages as numbers with the header saying `%` (e.g. `Share %` = `23.4`). Include a final `Total` row when it makes sense.
3. **Charts** (when they help, usually 1-3): follow the `charts-and-visualization` skill.
4. Optional **report** (docx or pdf) if the user wants something to share: title, key findings, charts described, table, method and caveats.

## In Synus cloud (no shell)
There is no Python, pandas or code execution. Skip any `pip install`, script or notebook step. Instead:
1. `read_file` the upload (csv, xlsx, xls, tsv). The result is text and may end with `[truncated]` (about 40,000 characters). If truncated, say so, analyze the rows you have, state the row count you actually saw, and offer to analyze the rest if the user splits the file or filters it. Never extrapolate totals from a partial file as if complete.
2. Do the arithmetic in-model, carefully:
   - Work group by group and write intermediate sums in your reasoning; for long columns add in chunks of ~10 and then add the chunk subtotals.
   - Cross-check: the sum of group totals must equal the grand total; shares must add to ~100%; counts must add to the row count. If they don't, find the mistake before answering.
   - Round only at the end (2 decimals for money, 1 for percentages). State "approx." if any figure depends on estimation.
   - For large files (hundreds+ rows), prefer counts, sums by a few groups and top-N lists over exotic statistics; say which figures are exact.
3. Show the method briefly in the answer (grouping, filters, formulas like "share = group revenue / total revenue").
4. Summary table: `create_file` with `kind=xlsx` and the content as a Markdown table or CSV text (header row first). It produces one sheet with a bold header; numbers like `1234.5` become real numeric cells. Do not put Excel formulas in cells; write computed values. Name it after the content, e.g. `sales-by-region-q3.xlsx`. Use `kind=csv` only if the user asks for CSV.
5. Charts: `create_file` with `kind=html` containing ONE complete self-contained HTML document with inline SVG charts (no Chart.js/D3/CDNs), or `kind=svg` for a single chart. Follow `charts-and-visualization` (`load_skill` it).
6. Report to share: `create_file kind=docx` or `kind=pdf` from Markdown (headings, bullets, a Markdown table of the summary).
7. If a cleaned copy of the data is wanted, emit it with `kind=xlsx` or `kind=csv` only when it fits the row limit and you read the whole file.

## With a shell (server runs)
Use Python with pandas (or polars) in a scratch folder: `df = pd.read_csv(path)` / `pd.read_excel(path)`; profile with `df.info()`, `df.describe(include="all")`, `df.isna().sum()`, `df.duplicated().sum()`; aggregate with `groupby(...).agg(...)`, `pivot_table`, `resample("M")` on a datetime index; write outputs with `df.to_excel("summary.xlsx", index=False)`; charts with matplotlib (`savefig(..., dpi=200, bbox_inches="tight")`) following `charts-and-visualization`. Keep the script alongside outputs so results are reproducible. Same report rules as above.

## Checklist before sending
- Profile and cleaning notes included; nothing dropped silently.
- Every number traceable; totals cross-checked; sample sizes stated.
- Insights ranked, each with a number and a so-what; facts vs hypotheses separated.
- Summary xlsx is tidy (one header row, numeric cells, units in headers).
- Truncation or partial-data caveats stated if they apply.
