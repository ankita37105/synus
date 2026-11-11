# Source: K-Dense scientific-agent-skills

- Repository: https://github.com/k-dense-ai/scientific-agent-skills
- Path: `skills/`
- Commit: `2d2065fb4520fa3f3f2bcf61cff26ec8b7eba4b5`
- License: MIT (Copyright (c) 2025 K-Dense Inc.); full text in `LICENSE` in this folder
- Imported: 2026-11-11

## Local changes

- Each `SKILL.md` frontmatter `description` was shortened to 200 characters or fewer. The meaning is the same.
- `exa-search` and `research-lookup` descriptions now say they need third-party API keys (Exa, Parallel/OpenRouter).
- All other files were copied unchanged. Bundled scripts were reviewed but never run during import.
- A `license:` field inside a skill's frontmatter names the license of the library that skill documents (for example Biopython or Matplotlib). The skill text itself is under the repository's MIT license.

## Imported skills (29)

astropy, biopython, citation-management, dask, database-lookup, exa-search,
experimental-design, exploratory-data-analysis, geopandas, hypothesis-generation,
markdown-mermaid-writing, market-research-reports, markitdown, matplotlib, networkx,
paper-lookup, peer-review, polars, research-grants, research-lookup,
scientific-visualization, scientific-writing, scikit-learn, seaborn,
statistical-analysis, statsmodels, sympy, timesfm-forecasting, transformers

## Notes

- `exa-search` needs the Exa API, and `research-lookup` needs the Parallel API (optionally OpenRouter). Both are third-party services that may charge.
- `citation-management` has an opt-in `--use-proxy` flag for Google Scholar that uses `scholarly`'s free public proxies. Leave it off.

## Not imported

- `infographics`: the whole skill depends on the paid OpenRouter image API. Its scripts also search the working directory and every parent directory for `.env` files to find an API key.
- `literature-review`: its bundled schematic scripts do the same upward `.env` search. It also overlaps the existing `science/biology-literature-review` skill.
