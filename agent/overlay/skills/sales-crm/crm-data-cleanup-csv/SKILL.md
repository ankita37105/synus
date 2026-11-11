---
name: crm-data-cleanup-csv
description: "Clean, normalize and dedupe CRM contact/lead CSV exports (HubSpot, Salesforce, Pipedrive, sheets) into an import-ready file."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [sales, crm, csv, data-cleaning, deduplication, hubspot, salesforce, pipedrive, pandas]
    related_skills: [lead-research-and-qualification, cold-email-sequence, docx-pdf-xlsx-generation, backups]
---

# CRM data cleanup (CSV)

Use when the user has a messy contacts, leads, companies or deals export and wants duplicates merged, fields normalized, junk flagged, and a file ready to re-import. Work on copies; the CRM itself is changed only by the user (or by you after explicit approval).

## 1. Ask for
- The export file(s), which CRM they come from and which CRM they go back into (import column names differ).
- What counts as a duplicate (default: same email; else same full name + company/domain).
- Merge rule when values conflict (default: keep the most recently updated record if a "last modified" column exists, else the first; list conflicts for review).
- Default phone country code, preferred name casing, required fields, and fields that must never change (IDs, owner, consent/opt-out flags).
- Whether this is a one-off or should run on every new export.
Never ask for CRM passwords in chat. If the export must be pulled from the CRM, use a vault label (SYNUS.md section 5) with `website-login-with-vault-credentials`, or the CRM's API key from the vault, and ask first.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug>
cp <export.csv> $P/raw/ && chmod 600 $P/raw/*      # contact data is personal data
file -i $P/raw/*.csv; head -3 $P/raw/*.csv; wc -l $P/raw/*.csv
# optional extras (the bundled script is stdlib only); Ubuntu 24.04 blocks system pip (PEP 668), so use a venv:
cd $P && python3 -m venv .venv && . .venv/bin/activate && pip install pandas openpyxl rapidfuzz phonenumbers email-validator
```

## 3. Procedure
1. Profile first: row count, columns, fill rate per column, distinct values for status/stage/country, obvious junk (`test`, `asdf`, `n/a`). With pandas: `df = pd.read_csv(f, dtype=str)`, `df.notna().mean().sort_values()`, `df[col].value_counts().head(20)`.
2. Run the bundled cleaner (never edits the input):
   ```bash
   python3 <skill_dir>/scripts/crm_clean.py raw/export.csv --out work/ --default-cc 1 \
       --map "Email 1=email,Account Name=company"
   ```
   It maps header aliases, trims and normalizes text, lower-cases and syntax-checks emails, flags role (info@) and freemail addresses, normalizes phones to `+<digits>`, reduces websites to a domain, merges duplicates (first non-empty value wins, conflicts logged) and writes `work/clean.csv`, `work/duplicates.csv`, `work/issues.csv`. Use `--encoding cp1252` for old Excel exports and `--delimiter ';'` if detection fails.
3. Go further with pandas where needed: `phonenumbers` for strict E.164 per country, `email-validator` (syntax and DNS only, `check_deliverability=True`; never SMTP probing), `rapidfuzz` for near-duplicate companies (`token_sort_ratio >= 92`, then human review), ISO 3166 country names, map free-text stages to the CRM's picklist values.
4. Preserve record IDs. For re-import, keep the CRM's ID column so the import updates instead of creating. For merges, produce `merge_pairs.csv` (`keep_id,merge_id`) and let the user run the CRM's native merge, which keeps activity history.
5. Never drop opt-out, unsubscribe, consent or "do not contact" flags; if duplicates disagree, the most restrictive value wins (fix this by hand after the script, which keeps the first value).
6. Rename columns to the target CRM's import headers (HubSpot: `Email`, `First Name`, `Last Name`, `Company Name`, `Phone Number`, `Website URL`; for Salesforce/Pipedrive use their import template).
7. Deliver to `~/synus/outputs/<slug>/`: `contacts-clean.csv`, `duplicates-merged.csv`, `needs-review.csv` (issues and conflicts), and a short `cleanup-report.md` with before/after counts and the rules applied.
8. Recurring: if asked, schedule a job that cleans each new file dropped in `raw/` and writes dated outputs; self-contained job prompt.

## Definition of done
- `rows_in == rows_kept + rows_merged + rows_dropped`, all counts reported; dropped rows saved, not discarded.
- No ID, owner or consent field changed unintentionally (diff a sample of 20 rows against the source).
- Zero exact duplicate emails in the output; every conflict listed in `needs-review.csv`.
- Output parses with pandas and matches the target CRM's import headers; user approved before any import.

## Pitfalls
- Excel mangles data: leading zeros in phones/ZIPs, long IDs turned into scientific notation, re-formatted dates. Read everything as strings and tell the user to import the CSV directly, not after opening it in Excel.
- Encodings: UTF-8 with BOM vs cp1252; check that accented names survive the round-trip.
- Shared inboxes (info@) and family members at one address are not always the same person.
- Name casing: do not "fix" `McDonald`, `van der Berg`, `O'Neil` or non-Latin names blindly; the script only re-cases all-upper or all-lower values.
- Fuzzy matching on company names alone merges different companies; require domain or country agreement.
- The script collapses newlines inside fields (e.g. notes); keep the original export if notes formatting matters.

## Safety
- Contact lists are personal data (GDPR/CCPA): files mode 600, never in public repos, URLs, or chat in full; show only small masked samples. Not legal advice.
- Ask before deleting records, running a CRM import, bulk updates via API, or mass merges; back up the original export first (`backups` skill).
- Never print CRM API keys or passwords; read them from the vault inside the script only.
