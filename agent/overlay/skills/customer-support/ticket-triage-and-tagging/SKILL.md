---
name: ticket-triage-and-tagging
description: "Design a tag taxonomy and priority rules, then auto-tag and prioritize a support ticket export or inbox, with volume reports."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [customer-support, triage, tagging, helpdesk, priority, sla, csv, classification]
    related_skills: [support-macro-library, faq-and-help-center-builder, refund-and-escalation-policy-draft, data-analysis-python, api-integration-webhooks, scheduled-job-design]
---

# Ticket triage and tagging

Use when the user has a pile of support tickets/emails and wants them categorized, prioritized, routed, or reported on ("what are customers complaining about?"), or wants an ongoing triage process for their helpdesk or shared inbox.

## 1. Ask for (once, then proceed with defaults)
- Ticket export: CSV/JSON/JSONL from the helpdesk (Zendesk, Freshdesk, Help Scout, Gmail/IMAP, form submissions). Date range. Which columns hold subject/body/id/created date/status.
- Existing tags or categories, teams/queues to route to, and SLA targets per priority (default: urgent 1h, high 4h, normal 1 business day, low 3 business days).
- What counts as urgent for this business (default: outage, security/account takeover, chargeback/fraud, legal threat, safety issue).
- One-off analysis or ongoing triage. Ongoing needs API or mailbox access via a vault label (SYNUS.md section 5), and the user's OK before anything is written back.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug>
cp <uploads> $P/raw/ && chmod 600 $P/raw/*      # tickets contain personal data
cd $P && git init -q && printf 'raw/\nwork/\n' > .gitignore
```
The bundled script is stdlib-only (`python3`). For deeper analysis: `uv init --no-readme -q && uv add pandas scikit-learn openpyxl`. Mailbox source: `getmail6` or Python `imaplib` (stdlib), read-only (`EXAMINE`, not `SELECT`).

## 3. Procedure
1. Inspect: `head -3 raw/*.csv`, `wc -l`, `file -i` for encoding. JSON: `python3 -c "import json;d=json.load(open('raw/x.json'));print(type(d), len(d))"`. Confirm the column mapping on 5 parsed rows before going further.
2. Taxonomy (keep it small): 8-20 tags, each with a one-line definition, mutually understandable by a new agent. Two axes is enough: topic (billing, refund, shipping, login-access, bug, feature-request, ...) and signal (angry, legal-threat, security, vip). Priority is separate from topic. Write it to `work/taxonomy.md`.
3. First pass with rules:
   ```bash
   python3 <skill_dir>/scripts/triage_tickets.py raw/tickets.csv --rules work/triage_rules.csv --out work/
   ```
   It writes a template `triage_rules.csv` (`pattern,tag,priority`, case-insensitive regex, all matches tag, highest priority wins) on the first run, then `tickets_tagged.csv`, `tag_counts.csv`, `untagged_sample.csv`. Use `--text-cols subject,body --id-col id` if auto-detection picks wrong columns.
4. Iterate: read `untagged_sample.csv`, add or tighten rules, re-run until untagged is under ~10% and a hand check of 30 random rows (`shuf -n 30 work/tickets_tagged.csv`) is at least ~90% right. Record precision per tag from that check. Watch false positives from short words (use `\b` boundaries).
5. Optional ML pass for messy data (only if rules plateau and there are 200+ hand-labelled rows): TF-IDF + LogisticRegression in scikit-learn, report per-tag precision/recall on a held-out split, and keep the rules for urgent tags (they must be explainable). Do not send ticket text to third-party APIs without the user's consent.
6. Report: tag volume and share, trend by week (`created_at`), median first-response / resolution time per tag if timestamps exist, SLA breach counts, top 5 drivers with example (anonymized) phrasing, and 3-5 recommendations (new macro, FAQ article, product fix). Deliver `~/synus/outputs/<slug>/triage-report.md` + `tickets_tagged.xlsx` (`docx-pdf-xlsx-generation`).
7. Ongoing triage (if asked, after approval): a scheduled job (`scheduled-job-design`) that pulls new tickets read-only, tags them, and either (a) posts a digest, or (b) writes tags/priority back via the helpdesk API using a vault label. Start in dry-run mode that logs intended changes to `~/synus/logs/<slug>-triage.log` for a few days; switch to write mode only when the user approves. Never auto-reply or close tickets from the job.

## 4. Definition of done
- Row count in = row count out; every ticket has a priority; untagged share stated.
- Taxonomy documented; rules file saved and versioned in git; spot-check accuracy stated with sample size.
- Urgent tickets listed separately at the top of the report with ids, so nothing urgent waits on a report.
- Report numbers trace to `tag_counts.csv` / the workbook.

## Pitfalls
- Too many tags: agents stop using them. Merge anything under ~1% volume into a parent tag.
- Quoted reply chains and signatures inflate matches; strip lines starting with `>` and text after `On ... wrote:` before matching when bodies include threads.
- Non-English tickets silently fall into untagged; check language mix (`uv add langdetect`) and add rules per language.
- Treating keyword matches as certain: "not a refund question" contains "refund". Spot-check.
- Exports often truncate bodies or include HTML; strip tags (`html.parser` in stdlib) first.

## Safety
- Tickets hold personal data: keep raw files mode 600, out of git and outputs; anonymize examples (no names, emails, order numbers, phone numbers) in reports.
- Helpdesk or mailbox credentials only via vault labels; never print them, never put them in the job prompt or logs.
- Ask before writing anything back to the helpdesk, sending replies, merging/closing/deleting tickets, or forwarding tickets anywhere.
- Security, legal-threat and privacy-request tickets go to a human; do not answer them automatically. Legal and privacy deadlines (e.g. data-request response times) vary by law and jurisdiction; this is not legal advice.
