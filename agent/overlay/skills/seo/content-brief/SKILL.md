---
name: content-brief
description: "Create an SEO content brief from SERP analysis: intent, outline, entities, questions, links, and acceptance criteria for the writer."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [seo, content, brief, outline, serp]
    related_skills: [keyword-research, on-page-optimization, web-research-report]
---

# Content brief

## Procedure
1. Take the target cluster from `keyword-research` (primary + secondary keywords).
2. Fetch the top 5-8 ranking pages (browser/web extract). For each, record: format, word count, H2 outline, unique angle, data/visuals used, date, weaknesses (thin, outdated, generic).
3. Collect People-also-ask and related searches; note questions the SERP leaves unanswered.
4. Decide the angle: what we can say that the top results do not (original data, experience, tool, clearer structure, newer facts).
5. Write the brief using the template below to `~/synus/outputs/<slug>/briefs/<keyword-slug>.md`.

## Template
```
# Brief: <working title>
Primary keyword: ... | Secondary: ... | Intent: ... | Page type: ...
Audience & stage: ...      Goal / CTA: ...
Angle / unique value: ...
Target length: N words (match SERP median, +20% if depth earns it)
Title options (3): ...     Meta description draft: ...
Outline:
  H1 ...
  H2 ... (what to cover, key facts, source)
  H2 ...
Must-answer questions: ...
Entities / terms to cover: ...
Evidence to include: stats with sources, examples, screenshots, quotes
Internal links (anchor -> URL): ...      External authority links: ...
Schema: ...   Images/visuals needed: ...
Do not: claims without sources, fluff intros, keyword stuffing
Acceptance criteria: answers intent in first 100 words; every stat sourced; reading level grade 8-10; all questions answered; unique angle present
```
Bar: a competent writer could draft from the brief alone with no extra research. Mark any unverified fact as "verify" with the source to check.
