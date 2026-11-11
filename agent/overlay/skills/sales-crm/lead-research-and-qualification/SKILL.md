---
name: lead-research-and-qualification
description: "Research target companies from public sources and score them against an ICP into a ranked, sourced lead list (CSV/xlsx)."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [sales, leads, prospecting, icp, qualification, bant, research, csv]
    related_skills: [web-research-report, web-scraping-respectful, source-verification, competitor-research, crm-data-cleanup-csv, cold-email-sequence]
---

# Lead research and qualification

Use when the user wants a list of companies (and the right role to contact) that fit their offer, or wants an existing lead list enriched and ranked. Output is a sourced, scored list, not a mailing blast. Business contacts only; no personal profiling.

## 1. Ask for (once, then use defaults)
- What they sell, price range, and 2-3 best current customers (the pattern to copy).
- ICP: industry, company size (employees/revenue), geography, tech used, trigger events (hiring, funding, new location, new regulation).
- Buyer roles to target (e.g. "Head of Operations"), and roles to exclude.
- Target count (default 50) and any existing list or CRM export to dedupe against.
- Hard exclusions: current customers, competitors, do-not-contact list, regions they cannot serve.
If a source needs a login (e.g. their CRM or a paid database), use a vault label per SYNUS.md section 5 and the `website-login-with-vault-credentials` skill, and ask first. Do not scrape sites that forbid it (LinkedIn and most data brokers do); use what the user exports themselves.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug>
cd $P && uv init --no-readme -q && uv add httpx selectolax pandas openpyxl rapidfuzz tldextract
# no uv (Ubuntu 24.04 blocks system pip, PEP 668): python3 -m venv .venv && . .venv/bin/activate && pip install httpx selectolax pandas openpyxl rapidfuzz tldextract
```
Write `work/icp.md` with the criteria and the scoring weights before searching, so the user can review them.

## 3. Procedure
1. Seed candidates from free public sources: web search, industry directories and association member lists, public company registries (UK Companies House API with a free key, OpenCorporates, SEC EDGAR full-text search for US public companies), job boards (hiring signals), conference exhibitor lists, the user's own customer list ("lookalikes").
2. Normalize each candidate: `company, domain, country, industry, size_band, source_url`. Get the registrable domain with `tldextract`; dedupe on domain, then fuzzy-match names with `rapidfuzz` (`token_sort_ratio >= 92`) and review matches by hand.
3. Enrich from the company's own site (respect robots.txt, 1 request/2-3 s, a clear User-Agent; see `web-scraping-respectful`): about/pricing/careers pages, tech hints (`curl -s https://<domain> | grep -oiE 'shopify|hubspot|wp-content|salesforce|stripe' | sort -u`), locations, recent news. Record the URL for every fact.
4. Find the buyer role: name and title only from public company pages, press releases or the user's own exports. Do not guess or brute-force email addresses, and do not use email-finder/verification services that ping mail servers without asking. Use a generic address (sales@, info@) or "contact via website form" when no published business address exists.
5. Score with a transparent rubric in `work/scoring.csv` (`criterion,weight,rule`), e.g. fit (industry, size, geo) 50, need/trigger signals 30, reachability 10, data confidence 10. Also tag BANT/MEDDIC-lite fields as `unknown` rather than inventing them.
6. Tier: A (score >= 75), B (50-74), C (< 50). Write one-line "why now" per A-lead, citing the source.
7. Deliver `~/synus/outputs/<slug>/leads-<YYYY-MM-DD>.xlsx` (sheets: Leads, Scoring, Sources, Excluded) and `leads.csv` with CRM-friendly headers (`Company,Website,Country,Industry,Employees,Contact Name,Title,Email,Phone,Score,Tier,Why Now,Source URL`), plus a 5-line `summary.md`.
8. If the user wants it recurring, schedule a job that re-checks trigger signals for the A/B list weekly and appends new ones; job prompt self-contained.

## Definition of done
- Every row has a source URL and a date checked; no invented emails, phone numbers or revenue figures (blank or `unknown` instead).
- Deduplicated against the user's existing list and exclusions; count of removed rows reported.
- Scoring rubric written down and applied consistently; top 10 spot-checked by hand.
- Files in `~/synus/outputs/<slug>/`, opened once with pandas to prove they parse.

## Pitfalls
- Company size from different sources disagrees; keep a band and the source, not false precision.
- Parent vs subsidiary vs franchise: decide which one buys and record it.
- Stale pages: check the copyright year/news dates; companies close or rebrand.
- Fuzzy dedupe false positives ("Acme Ltd" UK vs "Acme Inc" US): require domain or country match.
- Cost creep: paid enrichment APIs (Apollo, Clearbit, Hunter) are not free; ask before using any key, even one in the vault.

## Safety
- Collect only business-role data needed for outreach; no home addresses, personal social accounts, family or sensitive data. Honor GDPR/UK GDPR (legitimate interest needs a documented basis and a way to object), CCPA/CPRA, Canada CASL/PIPEDA, Australia Privacy Act. Not legal advice; recommend counsel for edge cases.
- Respect robots.txt, site terms and rate limits; never bypass logins, paywalls or CAPTCHAs.
- Keep lead files mode 600 and out of public repos. Never print vault secrets.
- Do not contact anyone in this skill; outreach goes through `cold-email-sequence` with the user's approval.
