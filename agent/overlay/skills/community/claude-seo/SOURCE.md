# Source

- Repository: https://github.com/agricidaniel/claude-seo
- Commit: 734998e5fdbb16cd96dbaafe2da24eee6fb0d291
- License: MIT (Copyright (c) 2026 agricidaniel), see `LICENSE` in this folder. Each skill also has an upstream `LICENSE.txt` pointer to the same MIT terms (seo-content-brief: Copyright (c) 2026 puneetindersingh).
- Imported: 2026-11-11

## Imported skills

All files of each skill folder were copied unchanged. The only edit: the `description` frontmatter of every skill was shortened to about 200 characters or less, keeping the meaning.

| Skill | Upstream path |
| --- | --- |
| seo-technical | skills/seo-technical |
| seo-page | skills/seo-page |
| seo-sitemap | skills/seo-sitemap |
| seo-hreflang | skills/seo-hreflang |
| seo-content | skills/seo-content |
| seo-content-brief | skills/seo-content-brief |
| seo-cluster | skills/seo-cluster |
| seo-local | skills/seo-local |
| seo-images | skills/seo-images |
| seo-plan | skills/seo-plan |
| seo-ecommerce | skills/seo-ecommerce |

## Notes

- Many of these skills mention helper commands such as `"${CLAUDE_PLUGIN_ROOT}/scripts/claude-seo" run <script>.py`. Those Python scripts come from the upstream plugin's root `scripts/` folder. They were NOT imported and are not included here. Without them, the agent should do the same checks by hand (fetch the page, read the HTML, and so on).
- They also mention upstream sub-agents (`seo-google`, `seo-dataforseo`, `seo-backlinks`, and others) that are not part of Synus.
- DataForSEO (used by seo-cluster, seo-images and seo-ecommerce) is a paid third-party API. The skills say it is optional and add a cost check before use. Without it, the skills fall back to free sources.

## Not imported

- seo (hub): it routes work to upstream agents and scripts that are not here, and it tells the agent to add a promotional community footer to its output.
- seo-audit: same skill as community/marketingskills/seo-audit. The upstream version also needs upstream agents and scripts.
- seo-programmatic: same skill as community/marketingskills/programmatic-seo.
- seo-geo: same skill as community/marketingskills/ai-seo.
- seo-schema: same skill as community/marketingskills/schema.
- seo-competitor-pages: same skill as community/marketingskills/competitors.
