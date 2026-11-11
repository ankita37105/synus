# Source: K-Dense claude-scientific-skills

- Repository: https://github.com/k-dense-ai/claude-scientific-skills (same repository as `k-dense-ai/scientific-agent-skills`, already imported in `../scientific-agent-skills/`)
- Path: `skills/` (the suggested `scientific-skills/` path does not exist at this commit)
- Commit: `2d2065fb4520fa3f3f2bcf61cff26ec8b7eba4b5`
- License: MIT (Copyright (c) 2025 K-Dense Inc.); full text in `LICENSE` in this folder
- Imported: 2026-11-11

## Imported skills (4)

pydeseq2, rdkit, scanpy, shap

## Local changes

- Each `SKILL.md` frontmatter `description` was shortened to 200 characters or fewer. The meaning is the same.
- All other files were copied unchanged. Bundled scripts were reviewed but never run during import.
- A `license:` field inside a skill's frontmatter names the license of the library that skill documents (for example Scanpy or RDKit, BSD-3-Clause). The skill text itself is under the repository's MIT license.

## Notes

- Each skill ends with a "Citing Scientific Agent Skills" section asking the agent to cite the K-Dense paper (arXiv:2609.00065) and optionally fetch its arXiv record. This is harmless, but you can ignore it.
- `shap` uses `uv` to install `shap[plots]==0.52.0`. `scanpy`'s R interop reference installs packages from CRAN, Bioconductor, and GitHub (`mojaveazure/seurat-disk`) only when you ask it to.

## Not imported

- exploratory-data-analysis, statistical-analysis, scikit-learn, polars, matplotlib, seaborn, statsmodels, biopython, citation-management, scientific-writing, markitdown, networkx, sympy, dask, timesfm-forecasting: already imported from the same commit in `../scientific-agent-skills/`.
- `literature-review`: `scripts/generate_schematic.py` searches the working directory and every parent directory for `.env` files to find `OPENROUTER_API_KEY` (a paid API). It also overlaps the existing `science/biology-literature-review` skill.
