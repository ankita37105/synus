---
name: visa-and-document-checklist
description: "Build a travel document checklist (visa, passport validity, transit, health, customs) verified against official government sources."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [travel, visa, passport, entry-requirements, documents, checklist, official-sources]
    related_skills: [source-verification, web-research-report, itinerary-builder, packing-list-generator, docx-pdf-xlsx-generation]
---

# Visa and document checklist

Use when the user asks whether they need a visa, what documents to bring, or how long their passport must be valid for a trip. Entry rules change often and depend on nationality, residence, purpose and route. Every requirement in the output must come from an official source and carry its URL and access date. This is informational, not legal or immigration advice; the destination's authorities and the airline have the final say.

## 1. Ask for (once)
- Every traveller's nationality (all passports held) and country of residence; any residence permits or existing visas.
- Destination(s), every transit country (including airside connections), dates of entry/exit, total stay length.
- Purpose: tourism, business, study, work, visiting family, remote work. Mode: air, land, sea.
- Minors travelling with one or no parent; pets; medications (especially controlled ones); drones; large cash amounts.
Never ask for passport numbers, scans, or ID copies. You do not need them to build the checklist. Never fill in or submit a visa/ETA application for the user unless they explicitly ask, and even then stop before any payment or declaration and hand over to them.

## 2. Official sources, in priority order
1. The destination government: foreign ministry/immigration authority/e-visa portal, and its embassy or consulate in the user's country.
2. The user's own government travel advice (for example travel.state.gov, gov.uk/foreign-travel-advice, smartraveller.gov.au, travel.gc.ca). Good for summaries and links, but the destination's rules win.
3. Regional systems from their official sites only: EU Schengen and EES/ETIAS on europa.eu, US ESTA on esta.cbp.dhs.gov, UK ETA on gov.uk, Canada eTA on canada.ca, Australia ETA on homeaffairs.gov.au.
4. Health: WHO and the destination's health ministry; the user's national travel-health service (for example CDC Travelers' Health).
5. The airline's own entry-requirements page (airlines check documents at boarding).
Not sufficient alone: visa agencies, blogs, forums, AI summaries, "check-my-visa" sites. Lookalike sites charge high fees for free or cheap e-visas: confirm the domain is the government's (gov TLD, linked from the embassy site) before citing it, and warn the user.

## 3. Procedure
1. Project setup: `P=~/synus/projects/<slug>; mkdir -p $P/research ~/synus/outputs/<slug>`.
2. For each (traveller nationality x country entered or transited) pair, open the official pages. Save a text copy for the evidence trail:
   ```bash
   curl -sL -A "Mozilla/5.0 (synus research)" "<official-url>" -o research/<country>-$(date +%F).html
   python3 -c "import html,re,sys;t=open(sys.argv[1],encoding='utf-8',errors='ignore').read();t=re.sub(r'(?s)<(script|style).*?</\1>','',t);print(html.unescape(re.sub(r'<[^>]+>',' ',t)))" research/<file>.html | tr -s ' \n' | grep -iE -m20 "visa|passport|valid|month|days"
   ```
   JavaScript-heavy portals: use the browser tool and read the page; do not bypass CAPTCHAs or bot checks.
3. For each pair record: visa needed (no / visa-free / ETA / e-visa / visa on arrival / embassy visa), maximum stay and how it is counted (for example 90 days in any 180 for Schengen), passport validity rules (months beyond departure, blank pages, issued within 10 years), transit rules (airside vs landside), fees, processing times, where to apply, and the source URL + date.
4. Cross-check: when two official sources disagree, report both and recommend contacting the embassy. When the official page is undated or unclear, say so.
5. Compute dates for the user: passport expiry vs required validity, latest date to apply given processing time, stay-length counting against the rule. Use `python3 -c "import datetime as d; ..."` and show the arithmetic.
6. Add the other documents: return/onward ticket, accommodation proof, proof of funds, travel insurance (required for some visas), vaccination certificates (for example yellow fever when arriving from risk countries), parental consent letter for minors, international driving permit, customs declarations (cash limits, food, medications with prescription and letter), pet documents.
7. Deliver `~/synus/outputs/<slug>/travel-documents.md` (and PDF via `docx-pdf-xlsx-generation` if wanted): a per-traveller checklist table with status boxes, key dates (apply-by, passport-expiry check), the sources list, and the disclaimer.
8. If the trip is months away, offer (do not create without a yes) a scheduled job that re-checks the official pages a few weeks before departure and reports changes.

## Definition of done
- Every traveller x country (including transits) has a verdict with an official source URL and access date.
- Passport validity checked against each rule with real dates; apply-by dates computed from stated processing times.
- Conflicts and unverifiable points flagged, with "contact the embassy/consulate" where needed.
- Disclaimer present: informational only, not legal or immigration advice; confirm with the authorities and the airline before travel.

## Pitfalls
- Nationality vs residence: rules usually follow the passport used to enter; dual nationals may have to enter on a specific passport.
- New systems being introduced (EES, ETIAS, UK ETA and similar): check current status and start dates on the official site; do not rely on dates you remember.
- Transit can require a visa even airside; separate tickets mean landside transit.
- Schengen 90/180 counting includes previous trips in the window.
- Passport "validity" sometimes counts from arrival, sometimes from departure; damaged passports can be refused.
- Embassy pages are sometimes outdated; the immigration authority's page usually wins. Say which you relied on.

## Safety
- Never misrepresent purpose, funds or ties, and never help the user do so; no fake bookings or documents. Suggest legitimate options (correct visa type, professional immigration help).
- Do not collect or store passport numbers, scans or ID images; if the user uploads them anyway, keep them mode 600 in the project, do not repeat them, and suggest deleting them when done (ask before deleting).
- Do not submit applications or pay fees on the user's behalf; hand them the official link.
- Never print vault secrets; refer to logins by label.
- Not legal advice: recommend a qualified immigration lawyer or the consulate for work, study, residence or complex cases.
