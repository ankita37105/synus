# Source

- Repository: https://github.com/mattpocock/skills
- Commit: 4ae2317ddb22b046e26455e4f9c9b3aaaf62212d
- License: MIT (Copyright (c) 2026 Matt Pocock), see `LICENSE` in this folder
- Imported: 2026-11-11

## Imported skills

Files copied unchanged, except that the `description` frontmatter of three skills was shortened to fit about 200 characters (`codebase-design`, `to-tickets`, `setup-pre-commit`).

| Skill | Upstream path |
| --- | --- |
| tdd | skills/engineering/tdd |
| codebase-design | skills/engineering/codebase-design |
| improve-codebase-architecture | skills/engineering/improve-codebase-architecture |
| domain-modeling | skills/engineering/domain-modeling |
| to-spec | skills/engineering/to-spec |
| to-tickets | skills/engineering/to-tickets |
| implement-spec | skills/engineering/implement-spec |
| triage | skills/engineering/triage |
| retro | skills/engineering/retro |
| setup-matt-pocock-skills | skills/engineering/setup-matt-pocock-skills (dependency: to-spec, to-tickets, implement-spec and triage need the issue-tracker config it writes) |
| handoff | skills/productivity/handoff |
| writing-for-agents | skills/productivity/writing-for-agents |
| grill-me | skills/productivity/grill-me |
| grilling | skills/productivity/grilling (dependency: grill-me, improve-codebase-architecture and triage call it) |
| setup-pre-commit | skills/misc/setup-pre-commit |

## Not imported

- `engineering/code-review`: duplicates the Synus `software/code-review` skill and has the same name.
- `engineering/diagnosing-bugs`: duplicates the Synus `software/debugging` skill, which uses the same reproduce, minimise, hypothesise loop.
- `engineering/research`: duplicates the Synus `research/web-research-report` skill and is much thinner.

## Notes

- `tdd` points to a `code-review` skill. In Synus that resolves to `software/code-review`.
- `improve-codebase-architecture` writes an HTML report that loads Tailwind and Mermaid from public CDNs.
- `setup-pre-commit` installs husky, lint-staged and prettier from npm and makes a commit.
- `triage` and `to-tickets` can post comments, apply labels and close issues on GitHub or GitLab through `gh` or `glab`.

