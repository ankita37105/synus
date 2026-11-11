# Source

- Repository: https://github.com/coreyhaines31/marketingskills
- Commit: 3e729622e3de0c82abdb906190d91f9018045872
- License: MIT (Copyright (c) 2025 Corey Haines), see `LICENSE` in this folder
- Imported: 2026-11-11

## Imported skills

All files of each skill folder were copied unchanged, except that the `description` frontmatter of every skill was shortened to about 200 characters or less. The meaning stayed the same.

| Skill | Upstream path |
| --- | --- |
| seo-audit | skills/seo-audit |
| ai-seo | skills/ai-seo |
| programmatic-seo | skills/programmatic-seo |
| schema | skills/schema |
| site-architecture | skills/site-architecture |
| copywriting | skills/copywriting |
| copy-editing | skills/copy-editing |
| content-strategy | skills/content-strategy |
| cro | skills/cro |
| ab-testing | skills/ab-testing |
| analytics | skills/analytics |
| conversion-tracking | skills/conversion-tracking |
| cold-email | skills/cold-email |
| emails | skills/emails |
| pricing | skills/pricing |
| launch | skills/launch |
| competitors | skills/competitors |
| customer-research | skills/customer-research |
| marketing-plan | skills/marketing-plan |
| social | skills/social |
| link-building | skills/link-building |
| competitor-profiling | skills/competitor-profiling |
| product-marketing | skills/product-marketing |

## Overlap with Synus skills

Some of these overlap with short Synus skills (about 2 to 6 KB each). The upstream skills are kept because they are much more detailed, with reference files and evals:

- `seo-audit` overlaps `seo/technical-seo-audit` and `seo/on-page-optimization`
- `copywriting` overlaps `marketing/landing-page-copy`
- `emails` overlaps `marketing/email-campaign`
- `social` overlaps `marketing/social-content-calendar`
- `cold-email` overlaps `sales-crm/cold-email-sequence`
- `competitor-profiling` overlaps `marketing/competitor-research`
- `content-strategy` overlaps parts of `seo/content-brief` and `seo/keyword-research`

## Notes

- Many skills first read a shared context file, `.agents/product-marketing.md`, which the `product-marketing` skill writes.
- The skills point to sibling skills that were not imported (for example signup, onboarding, popups, offers, paywalls, attribution, ads, ad-creative, prospecting, sales-enablement, sms, marketing-ideas, public-relations, directory-submissions, referrals, community-marketing, influencer-marketing, reverse-engineer-marketing). Those references will not resolve in Synus.
- Some links go to `tools/` docs in the upstream repo, which were not copied.
- Upstream marks its paid "Verified Partners" (for example Converly and Ploy) with a diamond symbol and tells the agent to disclose this. Free alternatives are listed next to them.
- `competitor-profiling` prefers the Firecrawl and DataForSEO MCP servers, which are paid services. It falls back to plain web fetches and any other connected SEO data source.
- `conversion-tracking` includes client-side JS snippets and GTM container JSON for the user's own site. They only push to `dataLayer` and load the official ad-platform pixels. It also includes two local Python helpers (`scripts/build_recipe.py`, `scripts/check_recipes.py`) that use only the standard library and make no network calls.
- `ai-seo` and `conversion-tracking` mention `curl -I` checks of the user's own URLs and optional `npx` scoring tools. None of them pipe a remote script into a shell.
