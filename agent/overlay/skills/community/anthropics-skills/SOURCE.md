# Source: anthropics/skills

- Repository: https://github.com/anthropics/skills
- Commit: 2c5958ecac7cee2b583967a2c4981d0f4a75c579
- License: Apache-2.0 (Copyright 2026 Anthropic, PBC). The repo has no root LICENSE; each skill folder ships its own Apache-2.0 `LICENSE.txt`, kept in place. A copy of the Apache-2.0 text is in `LICENSE` in this folder.
- Imported: 2026-11-11

## Imported skills

Files copied unchanged, except that the `description` frontmatter of every skill below was shortened to fit about 200 characters.

| Skill | Upstream path |
| --- | --- |
| pdf | skills/pdf |
| docx | skills/docx |
| xlsx | skills/xlsx |
| pptx | skills/pptx |
| mcp-builder | skills/mcp-builder |
| webapp-testing | skills/webapp-testing |
| frontend-design | skills/frontend-design |
| web-artifacts-builder | skills/web-artifacts-builder |
| algorithmic-art | skills/algorithmic-art |
| theme-factory | skills/theme-factory |
| internal-comms | skills/internal-comms |

## Not imported

- `skill-creator`: duplicates `community/superpowers/writing-skills`; its eval and description-optimisation scripts call the `claude` CLI (Claude Code) and target claude.ai/Cowork, which Synus does not have.
- `canvas-design`: bundles about 80 font files under the SIL Open Font License 1.1, which is outside the accepted license list.
- `brand-guidelines`: Anthropic's own brand colours and typography. No use to Synus users, and Apache-2.0 grants no trademark rights.
- `doc-coauthoring`: the folder has no LICENSE file and the repo has no root LICENSE (the README says only that "many" skills are Apache-2.0).
- Not in the requested list and not reviewed: `academy-guide`, `claude-api`, `discernment-nudge`, `slack-gif-creator`.

## Notes

- `pdf`, `docx`, `xlsx` and `pptx` are more complete than the Synus `docs/docx-pdf-xlsx-generation` skill and overlap with it. `pptx` has no Synus counterpart.
- `docx`, `xlsx` and `pptx` share `scripts/office/soffice.py`. When AF_UNIX sockets are blocked it compiles a small C shim with `gcc` into the system temp dir (`lo_socket_shim.so`) and loads it with `LD_PRELOAD` for LibreOffice. It reuses an existing file at that path, so on a shared host another user could plant one there.
- `mcp-builder`: the evaluation harness (`scripts/evaluation.py`) uses the paid Anthropic API and needs `ANTHROPIC_API_KEY` (`reference/evaluation.md` documents this).
- `web-artifacts-builder`: `init-artifact.sh` runs `npm install -g pnpm` if pnpm is missing, then installs many npm packages. It unpacks a bundled `shadcn-components.tar.gz`, which holds only shadcn/ui `.tsx`/`.ts` source. The description was written for claude.ai artifacts, but the output is a generic single-file HTML bundle.
- `algorithmic-art` loads p5.js from cdnjs and fonts from Google Fonts. `webapp-testing` needs Playwright. `theme-factory` includes a 10-page PDF showcase with no JavaScript or embedded files.

