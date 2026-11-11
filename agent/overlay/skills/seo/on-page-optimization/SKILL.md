---
name: on-page-optimization
description: "Optimize an existing page for a target keyword: title, meta, headings, content, internal links, schema, images."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [seo, on-page, metadata, schema, internal-links]
    related_skills: [technical-seo-audit, keyword-research, content-brief]
---

# On-page optimization

Inputs: URL (or file), primary keyword, intent. Record before-state first (run `technical-seo-audit/scripts/audit_page.py`) so improvement is provable.

## Checklist
1. **Intent match**: read the top 5 results for the keyword. Does the page answer the same question, in the same format, at least as completely? If not, fix content before polishing tags.
2. **Title** (50-60 chars): primary keyword near the front, a benefit or hook, brand at end. Unique per page.
3. **Meta description** (140-160): what the reader gets + a reason to click; not stuffed. It is not a ranking factor but drives CTR.
4. **URL**: short, lowercase, hyphenated, keyword included; do not change live URLs without a 301.
5. **H1**: exactly one, matches title intent. H2s cover subtopics found in competitor outlines and People-also-ask questions; H3s for detail.
6. **First 100 words**: state the answer or the value; include the primary keyword naturally.
7. **Body**: specific facts, examples, numbers, original screenshots/data; short paragraphs; scannable lists/tables; update dates. No keyword stuffing; use synonyms and entities.
8. **Internal links**: 3-5 contextual links to relevant pages with descriptive anchors, and links to this page from 3+ related pages.
9. **External links**: cite authoritative sources; `rel` defaults fine.
10. **Images**: descriptive file names, `alt` text describing the image, width/height, WebP, lazy-load below the fold.
11. **Schema (JSON-LD)**: Article/Product/FAQ/BreadcrumbList as applicable; must match visible content; validate JSON.
12. **E-E-A-T**: author byline and bio, sources, contact/about links, last-reviewed date for YMYL topics.
13. **Social**: og:title, og:description, og:image (1200x630), twitter:card.

## Deliver
Show a before/after table (title, meta, H1, word count, links, schema), the exact edits (diff or patched file), and the re-audit output. Back up the file or commit before editing. If editing a live CMS needs a login, use the vault and ask before publishing. Do not promise ranking; re-measure in 4-8 weeks (see workflow `daily-seo-monitor`).
