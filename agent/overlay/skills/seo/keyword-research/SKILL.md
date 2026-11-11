---
name: keyword-research
description: "Find, cluster and prioritize keywords by intent, difficulty and opportunity using free sources; produce a keyword map."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [seo, keywords, intent, clustering, serp]
    related_skills: [content-brief, on-page-optimization, competitor-research]
---

# Keyword research

Be honest about data: without a paid tool (Ahrefs, Semrush, DataForSEO, Google Ads Keyword Planner) you have no true volume numbers. Say so, and use relative signals. If the user provides a tool login in the Env vault, use it per the vault rules.

## 1. Seed
From the business: products/services, audience problems, brand terms, competitors. Write 10-20 seeds in `keywords/seeds.txt`.

## 2. Expand (free sources)
- Google autocomplete: `curl -s "https://suggestqueries.google.com/complete/search?client=firefox&q=<seed>+"` and with each letter a-z appended, and prefixes (how, best, vs, for, near me).
- "People also ask" and "related searches" from SERP pages fetched with the browser tool, at low rate.
- Competitor sites: page titles/H1s/sitemap URLs (see `competitor-research`).
- Communities (Reddit, forums, Quora): phrases real users type.
- Google Trends for seasonality and rising terms if reachable.

## 3. Classify intent
Informational (how, what, guide) / Commercial (best, vs, review, alternatives) / Transactional (buy, price, near me, pricing) / Navigational (brand). Map intent to page type: guide, comparison, product/landing, tool.

## 4. Score
Per keyword record: intent, est. difficulty (SERP check: who ranks, domain strength, are results thin/outdated/forums?), business value 1-5, fit 1-5. Priority = value x fit x ease. Low-difficulty signals: forums/UGC in top 10, outdated posts, exact-match titles absent, small sites ranking.

## 5. Cluster and map
Group keywords that share one SERP intent (same top results) into one page. One primary keyword + 3-8 secondary per page. Output `keyword-map.csv`: cluster, primary, secondary, intent, page type, target URL (existing or new), priority, notes. Avoid cannibalization: no two pages for one cluster.

## Deliverable
`~/synus/outputs/<slug>/keyword-research.md` + CSV: top 20 opportunities with rationale, quick wins, a 90-day content order, assumptions, and data caveats.
