# Workflow: invoice and expense monthly close

**Purpose:** close the month: reconcile invoices and payments, categorize expenses, chase overdue invoices (as drafts), and produce a summary pack.
**Skills:** invoice-and-bookkeeping-automation, personal-budget-analysis, dataset-prep-and-cleaning, docx-pdf-xlsx-generation, email-draft-assistant, scheduled-job-design, progress-reporting.
**Trigger:** on demand, or monthly via cron (e.g. `0 9 2 * *`). When scheduled, only prepare; never send.

## Inputs
Month to close; invoice list/export; bank or card statements (CSV); expense receipts folder; chart of categories; currency and tax notes; payment terms; where files live. Financial data stays on the VPS; accounting software logins by vault label only.

## Steps
1. **Collect**: put inputs in `~/synus/projects/<slug>-books/YYYY-MM/raw/` (read-only copy; never edit originals).
2. **Clean**: normalize dates, amounts, currencies, duplicates with `dataset-prep-and-cleaning`; write `clean/` CSVs and a log of what was changed.
3. **Match**: run `invoice-and-bookkeeping-automation/scripts/ar_match.py` to match payments to invoices; list unmatched in both directions.
4. **Categorize** expenses with the category list; flag uncertain ones and anything unusual (new vendor, large amount, possible duplicate, no receipt) instead of guessing.
5. **Overdue**: list invoices past terms by age; draft polite reminders with `email-draft-assistant` as files, not sent.
6. **Summary**: income, expenses by category, net, outstanding receivables, vs previous month, in `Close-YYYY-MM.xlsx` plus a one-page `summary.md` or PDF (`docx-pdf-xlsx-generation`). Recompute totals independently and check they tie to statements.
7. **Archive**: save the pack under `~/synus/outputs/<slug>/YYYY-MM/` and back it up.

## Checkpoints (stop and ask)
- Before sending any reminder, invoice, or email.
- Before changing, voiding, or deleting any invoice or record in accounting software.
- Before categorizing uncertain items, writing off bad debt, or booking tax-related entries.
- Before moving or paying money (never do this; hand off to the user).

## Definition of done
Totals tie to bank statements to the cent; every unmatched item and flag is listed with a proposed action; draft reminders ready; pack archived; no originals modified.

## Report
Result: income, expenses, net, outstanding; reconciliation status (tied or the difference); items needing the user, ordered by amount; file paths. This is informational bookkeeping help, not tax or accounting advice; recommend the accountant for filings.
