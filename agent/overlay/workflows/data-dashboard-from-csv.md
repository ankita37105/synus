# Workflow: data dashboard from CSV

**Purpose:** turn one or more CSV files into a cleaned dataset and a usable dashboard (static HTML or small web app) with the key numbers and charts.
**Skills:** dataset-prep-and-cleaning, sql-query-optimization (if SQL is used), fullstack-webapp, testing, ui-design-system-tokens, accessibility-audit, vps-deploy-caddy, docx-pdf-xlsx-generation (optional export), progress-reporting.
**Trigger:** on demand; refresh can be scheduled with cron if the CSV is updated regularly.

## Inputs
CSV files (placed on the server or a URL the user owns); what decisions the dashboard supports; key metrics and dimensions; audience; refresh frequency; who may view it (public, password, private only). Treat data with personal information as sensitive.

## Steps
1. **Profile**: `~/synus/projects/<slug>/` with `DATA.md`: columns, types, row counts, nulls, duplicates, outliers, date range. Do not edit the originals; keep them in `raw/`.
2. **Clean** with `dataset-prep-and-cleaning`: fix types, dates, currencies, duplicates; log every change and the rows dropped. Write `clean/data.csv` (or SQLite).
3. **Metrics**: define each KPI in `METRICS.md` (formula, filters); compute in code and cross-check totals against the raw file.
4. **Build**: a single-page dashboard (KPI cards, 3-6 charts, a filter, a table with search) using `fullstack-webapp` and `ui-design-system-tokens`; static HTML with embedded data is fine for small files, SQLite plus a small API for large ones. Label axes, units and date ranges.
5. **Test**: assertions that KPI values equal the independent computation; empty-filter case; check `accessibility-audit` basics (contrast, labels, keyboard) and mobile width.
6. **Deploy**: local preview first. Publishing on a URL uses `vps-deploy-caddy`, bound to loopback with Caddy; add basic auth if the data is not public.
7. **Refresh (optional)**: a script that re-runs cleaning and the build; register it with `cronjob_manage` only if the user wants it.

## Checkpoints (stop and ask)
- Before exposing the dashboard on a public URL, especially with personal or business-sensitive data.
- Before dropping or imputing more than a few percent of rows.
- Before sending the dashboard or data to any third-party service or paid API.
- Before scheduling refreshes that overwrite the published version.

## Definition of done
Dashboard opens and works on desktop and phone width; every KPI reconciles to the source; cleaning log and METRICS.md present; access level confirmed by the user; run and refresh instructions in NOTES.md.

## Report
Result: how to open it (path or URL, access method); the 3 headline numbers; data quality issues and what was done about them; assumptions in metric definitions; suggested next analysis.
