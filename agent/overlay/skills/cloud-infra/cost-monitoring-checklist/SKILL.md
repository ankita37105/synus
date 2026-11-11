---
name: cost-monitoring-checklist
description: "Review cloud/SaaS spend: inventory paid services, check budget alerts, find waste, schedule a monthly cost report. Not financial advice."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [cost, finops, billing, budget-alerts, cloud, saas, monitoring]
    related_skills: [monitoring, s3-compatible-storage-setup, scheduled-job-design, personal-budget-analysis, backups]
---

# Cost monitoring checklist

Use when the user asks what their infrastructure costs, wants budget alerts, got a surprise bill, or wants a recurring cost check. Informational only, not professional financial or accounting advice.

## 1. Ask for (once)
- Providers/services they pay for (VPS, domains, Cloudflare, storage, email, model/API providers, SaaS), or billing CSV/PDF exports and invoices.
- Monthly budget and alert thresholds (default: 80% and 100%).
- For live data: a vault label per provider with a read-only / billing-viewer API token. Never request or use an owner or admin credential for this.
- Where to send the report (Synus task result by default).

## 2. Inventory: `~/synus/projects/<slug>/costs.csv`
Columns: `provider,service,plan,billing_cycle,amount,currency,renews_on,project,usage_driver,source,notes`.
Sources, in order of preference:
1. Billing exports the user provides (CSV; PDFs via `pdftotext -layout`, apt `poppler-utils`). Check totals against the invoice.
2. Provider read-only APIs, tokens loaded from the vault inside the script (`urllib.request` or `requests`), never in argv. Examples: Hetzner Cloud `GET https://api.hetzner.cloud/v1/servers` (map server types to the price list), DigitalOcean `GET https://api.digitalocean.com/v2/customers/my/balance` and `/v2/customers/my/invoices`, AWS `aws ce get-cost-and-usage --time-period Start=YYYY-MM-01,End=YYYY-MM-DD --granularity MONTHLY --metrics UnblendedCost --group-by Type=DIMENSION,Key=SERVICE` (Cost Explorer API calls are billed per request: ask first and cache results).
3. This VPS (what runs here that may cost money elsewhere):
   ```bash
   systemctl --user list-units --type=service --state=running --no-pager
   systemctl --user list-timers --no-pager; crontab -l 2>/dev/null
   docker ps --format '{{.Names}} {{.Image}}' 2>/dev/null
   df -h ~; du -sh ~/synus/* 2>/dev/null | sort -h | tail; journalctl --user --disk-usage
   ```
4. Domains: `whois <domain> | grep -iE 'expir|registrar'` (apt `whois`) for renewal dates.

Summarize with the bundled script (stdlib only): totals per month per currency, per provider and per project, and renewals within N days:
```bash
python3 <skill_dir>/scripts/cost_summary.py ~/synus/projects/<slug>/costs.csv --budget 50 --currency EUR --renew-days 30
```

## 3. Checklist (mark each OK / ISSUE / N/A in the report)
- [ ] Budget alerts exist at every provider that supports them (AWS Budgets, GCP budgets, Azure cost alerts, DigitalOcean billing alerts, Hetzner usage limits). Give exact console steps; creating them is an account settings change, so ask first.
- [ ] Idle or forgotten resources: stopped-but-billed servers, unattached volumes, old snapshots, unused IPs, load balancers with no targets, leftover test environments.
- [ ] Storage growth: buckets without lifecycle rules, backups without retention, logs not rotated.
- [ ] Egress/bandwidth near plan limits; heavy static files could move to a CDN or R2.
- [ ] Oversized plans: CPU/RAM over time (`sar` from apt `sysstat`, or `vmstat 5 5`, `free -m`, `uptime` samples) vs plan size.
- [ ] Duplicate services (two monitoring tools, two storage providers holding the same data).
- [ ] Renewals within 30 days; annual billing only worth it if usage is stable.
- [ ] Model/API spend (LLM, SMS, email APIs): hard usage caps set, keys scoped per project.
- [ ] Free-tier cliffs: services that start billing past a quota (storage, egress, build minutes, requests).
- [ ] Taxes and FX fees understood (VAT lines, card currency conversion).

## 4. Report
`~/synus/outputs/<slug>/costs-<YYYY-MM>.md` plus the CSV: monthly total per currency, per provider and per project, month-over-month change, checklist results, upcoming renewals, and top 5 savings ideas each with estimated monthly saving and risk. Every number cites its source (invoice, API, estimate); mark estimates as such and quote pricing pages with the date checked.

## 5. Recurring (if asked)
Create a monthly job with `cronjob_manage` and a self-contained prompt: read `costs.csv`, refresh from the read-only sources, run `cost_summary.py`, write the month's report, and notify only when spend exceeds the threshold or a renewal is within 14 days. The job is strictly read-only: no deletions, downsizing or plan changes.

## Definition of done
- Every paid service the user named is in `costs.csv` with amount, cycle and source; the total reconciles with the latest invoices, or the gap is explained.
- Checklist fully marked; savings ideas quantified; budget-alert status per provider known.
- Recurring job (if requested) created and run once successfully.

## Pitfalls
- Billing data lags 24-48 h; mid-month numbers are partial. Pro-rate carefully and say so.
- Mixed currencies: report per currency or convert with a stated rate and date.
- Deleting a snapshot or volume "to save money" may destroy the only backup; find out what it is first.
- Prices and free tiers change; never rely on remembered prices without checking.

## Safety
- Credentials by vault label only, read-only scopes, never printed or written to reports, notes or logs.
- Never cancel, downsize, delete, or change plans or payment methods yourself: propose, and let the user act or explicitly approve each step.
- Billing data is sensitive: files mode 600, mask account and card numbers to the last 4.
- Not professional financial, tax or accounting advice.
