---
name: technical-documentation
description: "Write and verify READMEs, API references, how-to guides, runbooks and doc sites (MkDocs). Use when a project needs accurate, tested docs."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [docs, readme, api-docs, runbook, mkdocs, openapi, markdown, diataxis]
    related_skills: [long-form-article-writer, translation-and-localization, fullstack-webapp, api-backend]
---

# Technical documentation

Use when the user wants a README, setup guide, API reference, tutorial, runbook, architecture overview, changelog or a docs website for a codebase or service. Docs are done when a newcomer can follow them on a clean machine and get the stated result.

## 1. Inputs to ask for
- The code or system (repo path or URL) and which version/branch the docs describe.
- Audience: end users, developers integrating an API, contributors, or operators on call.
- Doc types needed and the output: Markdown in the repo, a static docs site, or DOCX/PDF.
- Existing docs, style guide, or a doc site they like.
Do not ask about anything you can learn by reading the code.

## 2. Pick the right doc type (Diataxis)
- Tutorial: a guided first success, start to finish, no choices.
- How-to guide: steps for one real task, assumes basics.
- Reference: complete and dry (CLI flags, config keys, endpoints, env vars), generated where possible.
- Explanation: why it works this way, architecture, trade-offs.
- Runbook: symptom -> check -> fix -> escalate, copy-pasteable commands.
Keep them in separate pages; do not mix a tutorial with a reference table.

## 3. Gather facts from the source, not memory
```bash
cd ~/synus/projects/<slug>    # or clone read-only into ~/synus/projects/<slug>-docs/src
git log --oneline | head -20; ls; cat package.json pyproject.toml Makefile 2>/dev/null | head -80
grep -rnE "os\.environ|process\.env|getenv" --include='*.py' --include='*.js' --include='*.ts' --include='*.go' . | head -50     # env vars
grep -rnE "@(app|router)\.(get|post|put|delete|patch)|app\.(get|post)\(" . | head -50   # routes
<cli> --help                                                                            # real flags
```
Record every command, port, env var and default you find in `docs-facts.md` with the file and line it came from.

## 4. Write
- README skeleton: name + one-line purpose; what it does (3 bullets); quickstart (install, configure, run, see result) in under 10 commands; configuration table (`VAR | default | meaning`); common tasks; troubleshooting; license.
- API reference: generate from the source of truth. FastAPI serves OpenAPI at `/openapi.json`; render it with Redoc (`npx @redocly/cli build-docs openapi.json -o api.html`) and lint it (`npx @redocly/cli lint openapi.json`). For Python libraries use `uv tool install pdoc` then `pdoc ./pkg -o docs/api`; for TypeScript `npx typedoc src/index.ts`.
- Runbooks: one page per alert or failure mode; every step is a command with expected output.
- Style: second person, present tense, imperative steps; one action per numbered step; show expected output after commands; use real values over `foo`; mark placeholders as `<like-this>`; code blocks tagged with a language.
- Never paste real secrets, tokens, internal hostnames or customer data into examples; use `.env.example` style dummies.

## 5. Docs site (optional)
```bash
uv tool install mkdocs --with mkdocs-material
mkdocs new . && $EDITOR mkdocs.yml      # theme: {name: material}, nav: tutorials/how-to/reference/explanation
mkdocs build --strict                   # fails on broken internal links and missing pages
```
Serve for review only on localhost (`mkdocs serve -a 127.0.0.1:8001`), or deploy as a static site with `vps-deploy-caddy` after asking.

## 6. Verify (the step most docs skip)
1. Fresh clone to a temp dir and follow the quickstart literally: `tmp=$(mktemp -d) && git clone <repo> $tmp/x && cd $tmp/x`. Fix the docs or the code where they disagree; note code bugs for the user instead of silently changing behaviour.
2. Run every command in the docs that is safe to run (skip anything destructive or costly, and say so).
3. Lint and link-check:
   ```bash
   npx --yes markdownlint-cli2 "**/*.md" "#node_modules"
   npx --yes markdown-link-check -q README.md
   ```
4. Diagrams as code so they stay editable: Mermaid blocks (render with `npx -p @mermaid-js/mermaid-cli mmdc -i d.mmd -o d.svg`).

## Quality bar (definition of done)
- Quickstart verified on a clean clone; commands copy-paste without edits other than marked placeholders.
- Every env var, flag and endpoint documented matches the code (from `docs-facts.md`).
- Lint clean, no broken links, `mkdocs build --strict` passes if a site exists.
- Version/date stated; changelog entry added if behaviour changed.
- Docs committed in the project repo (never commit to a user's remote without asking); exports in `~/synus/outputs/<slug>/`.

## Pitfalls
- Documenting what the code should do instead of what it does.
- Walls of prose where a table or numbered list fits.
- Stale screenshots; prefer text output or regenerate them.
- Hidden prerequisites (OS packages, Node/Python versions, ports): list them up front.

## Safety
- Read-only on code you were asked only to document; propose code changes separately.
- Do not push docs, publish a site or open pull requests without asking.
- Scrub secrets from logs and examples before quoting them; never print vault values. If a secret appears in the repo, tell the user to rotate it.
