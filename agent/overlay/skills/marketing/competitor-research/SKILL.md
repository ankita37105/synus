---
name: competitor-research
description: "Research competitors' positioning, pricing, features, content and SEO from public sources and produce a comparison with evidence."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [marketing, competitors, positioning, pricing, swot]
    related_skills: [web-research-report, keyword-research, source-verification]
---

# Competitor research

Public information only; no logging into competitors' products with fake identities, no scraping behind logins, respect robots.txt and terms.

## Procedure
1. **Define the set**: 4-8 competitors: direct (same solution), indirect (different solution, same problem), and the "do nothing/spreadsheet" alternative. Ask the user for known ones; find more via search, alternatives pages, G2/Capterra/Product Hunt, and "<product> vs" queries.
2. **Per competitor, collect (with source URL and fetch date)**:
   - Positioning: homepage headline, tagline, target customer, key claims.
   - Offer: features list, pricing tiers/limits, free trial, guarantees.
   - Proof: customers, case studies, review ratings and the most common praise/complaints (read 1-3 star reviews).
   - Marketing: top pages by sitemap, blog cadence, channels, ad copy (public ad libraries), email signup offer.
   - SEO: their title/H1 patterns, estimated target keywords (see `keyword-research`), backlinks if a tool is available.
   - Product signals: changelog, docs, status page, job postings (what they are building).
3. **Compare**: matrix of features/pricing/positioning; find gaps (what customers complain about that nobody fixes), and where the user's product is genuinely stronger or weaker.
4. **Recommend**: 3-5 actions (positioning angle, pricing moves, content to create, features to emphasize) tied to evidence.

## Output
`~/synus/outputs/<slug>/competitor-research.md`: one-page summary, comparison table, per-competitor notes with links, recommendations, and a "confidence/unknowns" section. Mark pricing as "as of <date>". Quote sparingly and cite. Never state something about a competitor you could not source.
