---
name: technical-seo-audit
description: "Audit a site's technical SEO (crawlability, indexability, metadata, speed, structured data) and deliver a prioritized fix list."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [seo, technical-seo, seo-audit, site-audit, audit, crawl, indexing, robots, sitemap, canonical, meta-tags, structured-data, schema, core-web-vitals, lighthouse]
    related_skills: [on-page-optimization, keyword-research, web-research-report]
---

# Technical SEO audit

Only audit sites the user owns or has permission to audit, at a polite rate (1-2 req/s).

## In Synus cloud (no shell)
No curl, Python, jq, `audit_page.py` or Lighthouse/Chromium: skip those commands. Instead:
- Site level: `fetch_url` `https://<site>/robots.txt` and the sitemap it lists (or `/sitemap.xml`, `/sitemap_index.xml`); `fetch_url` the http:// and www variants and compare final URLs to judge redirects and canonical host (hop counts may not be visible: mark as inferred).
- Pages: `fetch_url` the homepage plus 5-20 key sitemap URLs (stay polite). For each, read the raw HTML for title (length), meta description (length), canonical, robots meta, H1 count, rough word count, images without alt, JSON-LD types (check they parse), hreflang, Open Graph, viewport meta. Fetch one made-up URL to check it returns a real 404.
- Performance: Lighthouse cannot run. Note obvious issues visible in the HTML (render-blocking scripts/CSS, huge inline scripts, images without width/height or `loading="lazy"`) and tell the user to run PageSpeed Insights (pagespeed.web.dev) for measured Core Web Vitals; never invent LCP/CLS/INP numbers.
- Deliver: `create_file kind=md` (or `kind=docx`/`pdf` with the same Markdown) with the section 5 structure, plus `kind=xlsx` of the issues table (`Severity | Issue | URLs affected | Example URL | Why it matters | Fix`). Label every finding "measured" or "inferred".

## 1. Site-level checks
```bash
curl -s https://example.com/robots.txt          # blocks? sitemap line?
curl -s https://example.com/sitemap.xml | head -50
curl -sI http://example.com | head -5           # http -> https redirect, single hop
curl -sI https://www.example.com | head -5      # www/non-www canonical consistency
```
Verify: robots.txt does not block CSS/JS or key pages; sitemap lists only 200, canonical, indexable URLs; one canonical host; HTTPS valid (see `domain-ssl-setup`); no redirect chains over 1 hop.

## 2. Page-level crawl
Run `scripts/audit_page.py <url> [<url>...]` (needs `requests`, `beautifulsoup4`; `uv pip install` them). For a sitemap, loop over up to ~200 URLs from it. It reports per page: status, final URL, title (length), meta description (length), canonical, robots meta, H1 count, word count, images missing alt, JSON-LD types, hreflang, Open Graph, and response time. Output is JSON lines; aggregate with `jq` or Python.

## 3. Performance
`npx lighthouse https://example.com --only-categories=performance,seo,accessibility --output=json --chrome-flags="--headless=new --no-sandbox" --quiet > lh.json` (needs Chromium). Track LCP < 2.5 s, CLS < 0.1, INP < 200 ms. Typical fixes: compress and size images (WebP/AVIF, width/height attrs), lazy-load below fold, preload hero font/image, remove unused JS, enable gzip/brotli and caching headers.

## 4. Structured data and extras
Validate JSON-LD parses (`python -m json.tool`); use appropriate types (Organization, Article, Product, FAQ, BreadcrumbList). Check mobile viewport meta, 404 page returns 404, no soft-404s, no duplicate titles, internal links reach every important page within 3 clicks, no orphan pages (sitemap URLs not linked).

## 5. Deliverable
`~/synus/outputs/<slug>/seo-audit-<date>.md`:
- Summary score-card (pass/fail per area).
- Issues table: severity (high/med/low), URL count affected, example URLs, why it matters, exact fix.
- Quick wins first (under 1 hour each), then bigger projects.
Never state ranking guarantees. Mark what was measured versus inferred.
