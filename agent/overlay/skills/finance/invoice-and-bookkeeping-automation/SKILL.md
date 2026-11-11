---
name: invoice-and-bookkeeping-automation
description: "Generate invoices and keep a CSV/xlsx ledger with payment matching and aging. Use for small-business bookkeeping chores."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [finance, invoicing, bookkeeping, ledger, csv, xlsx, accounts-receivable, reconciliation]
    related_skills: [docx-pdf-xlsx-generation, personal-budget-analysis, data-analysis-python, email-campaign]
---

# Invoice and bookkeeping automation

Use when a freelancer or small business wants invoices generated, a ledger kept in CSV/xlsx, bank payments matched to invoices, overdue lists, or a monthly income/expense summary. This is bookkeeping support, not accounting or tax advice: tell the user to have an accountant review filings.

## 1. Ask for
- Business details for the invoice header (name, address, tax/VAT ID if any, logo file), payment terms (default Net 14), currency, bank/payment instructions to print.
- Tax rules they already use (VAT/GST/sales tax rate, reverse charge notes). Do not invent tax rates; ask or leave tax at 0 with a note.
- Existing data: client list, past invoices, numbering scheme (default `INV-YYYY-0001`, never reused, never renumbered), bank export CSV for matching.
- Where invoices go: files only (default), or emailed. Sending email is always ask-first.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{data,invoices,bank,reports} ~/synus/outputs/<slug>
cd $P && git init -q && uv init --no-readme -q && uv add pandas openpyxl jinja2 weasyprint
# weasyprint needs system libs (sudo apt install libpango-1.0-0 libpangoft2-1.0-0 libharfbuzz-subset0); ask first.
# No sudo: render HTML -> PDF with headless Chromium (npx playwright install chromium) or use reportlab (pure pip).
```
Data files (CSV is the source of truth, xlsx is generated for the user):
- `data/clients.csv`: `client_id,name,email,address,tax_id,currency,terms_days`
- `data/invoices.csv`: `invoice_no,client_id,issue_date,due_date,currency,subtotal,tax,total,status,paid_date,paid_amount,notes`
- `data/invoice_lines.csv`: `invoice_no,description,qty,unit_price,tax_rate`
- `data/ledger.csv`: `date,account,category,description,amount,currency,ref,source` (income +, expense -; `ref` = invoice_no or receipt file)

## 3. Procedure
1. Import existing records; validate: unique invoice numbers, totals = sum(lines) + tax (round per line to 2 dp, then sum), due_date = issue_date + terms. Report every mismatch instead of fixing silently.
2. New invoice: next number = max existing + 1 for the year. Render `invoices/<invoice_no>.html` from a Jinja2 template, then PDF (`weasyprint in.html out.pdf`). Include: seller and buyer details, number, issue/due dates, lines, tax breakdown, total, payment instructions, notes. Check the PDF opens (`pdftotext out.pdf - | head`, apt `poppler-utils`) and the total in the PDF equals `invoices.csv`.
3. Payment matching: normalize the bank export (see `personal-budget-analysis` for parsing quirks), then run
   ```bash
   python3 <skill_dir>/scripts/ar_match.py data/invoices.csv bank/export.csv --as-of 2026-11-30 --out reports/
   ```
   It matches credits to open invoices by invoice number in the description first, then by exact amount within 60 days of issue, writes `matches.csv`, `unmatched_payments.csv` and `aging.csv` (current, 1-30, 31-60, 61-90, 90+ days overdue; invoices whose match needs review stay in aging, flagged `pending_match`). Review fuzzy matches with the user before marking invoices paid; then update `status/paid_date/paid_amount`.
4. Expenses: add receipts as rows in `ledger.csv` with `ref` pointing at the stored file (`data/receipts/2026-11-03-hosting.pdf`). OCR scanned receipts with `tesseract` (apt `tesseract-ocr`) only as a draft; confirm amounts.
5. Monthly report: pandas pivot of ledger by month x category, invoiced vs collected, receivables total, top clients. Write `~/synus/outputs/<slug>/books-<YYYY-MM>.xlsx` (sheets: Summary, Ledger, Invoices, Aging) with openpyxl: frozen header, number formats `#,##0.00`, autofilter, totals with real formulas (`=SUM(...)`) so the user can audit.
6. Reminders: draft polite overdue reminders (invoice no, amount, due date, payment details) to `reports/reminders.md`. Do not send unless the user approves each batch.
7. Commit data and templates (`git add data templates && git commit`) after each session so every change is auditable.
8. Recurring (if asked): a monthly scheduled job that ingests new bank exports from `bank/`, runs matching and aging, regenerates the workbook and reports what needs the user. It must not send email or mark invoices paid without approval.

## Quality bar / done
- Invoice numbers unique and sequential; no gaps introduced by the agent; issued invoices never edited (corrections via credit note `CN-YYYY-0001`).
- Every total recomputed and equal to source; ledger balances to bank statement closing balance for the period (or the difference is explained).
- PDFs render with correct totals and dates; xlsx opens with formulas, not just pasted values.
- Report lists unmatched payments and overdue invoices explicitly.

## Pitfalls
- Floating point: use `decimal.Decimal` or round at each line; never compare floats for equality without rounding.
- Partial payments and bank fees (paid 995.00 on a 1,000.00 invoice): flag, do not auto-close.
- Currency mismatches between invoice and bank; exchange-rate differences go to a separate category.
- Locale dates and decimal commas in bank exports. Excel turning invoice numbers or IDs into numbers or dates: write them as text.
- Deleting or rewriting history in `ledger.csv`: append corrections instead.

## Safety
- Invoices and client data are confidential: mode 600 on data files, never commit to a public remote, mask bank account numbers in reports except where the user's own payment details must appear on their invoice.
- Bank or accounting-site logins only via vault labels (SYNUS.md section 5); never print them. Prefer the user downloading exports themselves.
- Never send invoices or reminders, initiate payments or refunds, or file anything with a tax authority. Ask before emailing clients and before deleting or overwriting any record.
- Not accounting, tax or legal advice; recommend an accountant for tax treatment and filings.
