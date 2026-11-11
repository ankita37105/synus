# Workflow: SEO content pipeline

**Purpose:** produce a batch of publish-ready, search-optimized articles: keywords, briefs, drafts, on-page polish, and a publishing queue.
**Skills:** keyword-research, content-brief, long-form-article-writer, on-page-optimization, source-verification, technical-seo-audit, plan-and-execute, progress-reporting.
**Trigger:** on demand (batch of 4-10 articles); can be re-run monthly.

## Inputs
Site URL and niche; audience; goal (leads, sales, authority); tone and brand rules; batch size; publishing method (markdown repo, WordPress, static site); existing content list; competitors.

## Steps
1. **Keywords**: run `keyword-research`, save `keywords.csv` (term, intent, difficulty guess, priority). Pick the batch, avoiding overlap with existing pages (cannibalization).
2. **Briefs**: one `content-brief` per article: intent, outline, questions to answer, internal links, sources to cite.
3. **Drafts**: delegate one subagent per article with a self-contained brief and the style guide (`long-form-article-writer`); each returns a markdown file with front matter (title, meta description, slug) and a source list.
4. **Verify**: with `source-verification`, open the cited URLs and check every statistic and quote. Remove or flag unsupported claims. No invented expertise, reviews or case studies.
5. **On-page**: apply `on-page-optimization` (title under 60 chars, meta description, heading structure, internal links, alt text, schema where useful).
6. **Pre-publish check**: if a staging URL exists, run `technical-seo-audit/scripts/audit_page.py` on it.
7. **Queue**: place files in `~/synus/outputs/<slug>/content/` with `calendar.md` (publish date per article). Optionally prepare a pull request or CMS drafts, never published.

## Checkpoints (stop and ask)
- Before publishing, scheduling live posts, or pushing to the site's repository or CMS.
- Before paid keyword or content APIs beyond trivial cost.
- Before health, legal or financial claims: add sources and a disclaimer, and flag them.

## Definition of done
Every article has a brief, verified sources, meta data, internal links and a clean audit; no duplicate topics; `calendar.md` written; all files in outputs.

## Report
Batch table (title, target keyword, word count, status), flagged claims, what needs the user (approve, publish, add images), suggested next batch.
