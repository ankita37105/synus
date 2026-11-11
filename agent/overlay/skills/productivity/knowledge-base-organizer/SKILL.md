---
name: knowledge-base-organizer
description: "Organize a folder of markdown/text notes: dedupe, fix broken links, add frontmatter and tags, build an index and search."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [productivity, knowledge-base, notes, markdown, obsidian, zettelkasten, search, wiki]
    related_skills: [technical-documentation, rag-pipeline-build, faq-and-help-center-builder, backups, weekly-planning-and-review]
---

# Knowledge base organizer

Use when the user has a messy pile of notes (Obsidian/Logseq vault, markdown folder, exported Notion/Evernote, text files) and wants it structured, deduplicated, linked and searchable, or wants a new knowledge base set up with conventions that stay tidy.

## 1. Ask for (once, then proceed with defaults)
- Location: an upload/zip, a git repo, or a folder already on the server. Which tool they open it with (Obsidian, VS Code, a static site), since link style depends on it (`[[wikilinks]]` vs `[text](path.md)`).
- Desired structure: by area (default PARA: Projects, Areas, Resources, Archive), by topic, or flat + tags.
- What may change: add frontmatter only (safest), rename files, move files, merge duplicates. Default: propose moves and merges, apply only after approval.
- Output: reorganized copy (default), an index page, a searchable static site, or a RAG index (`rag-pipeline-build`).

## 2. Setup (always work on a copy)
```bash
S=<slug>; P=~/synus/projects/$S; mkdir -p $P ~/synus/outputs/$S
cp -a <source> $P/kb-original && cp -a $P/kb-original $P/kb      # untouched original stays for rollback
cd $P/kb && git init -q
git config user.name >/dev/null || git config user.name Synus             # fresh node: no git identity yet
git config user.email >/dev/null || git config user.email synus@localhost
git add -A && git commit -qm "Import original notes"
command -v rg pandoc || echo "optional: sudo apt install ripgrep pandoc (ask first)"
uv venv -q $P/.venv && uv pip install -q --python $P/.venv/bin/python pyyaml   # optional, better frontmatter parsing; then run the audit with $P/.venv/bin/python (works without it)
```
Exports: Notion zip -> `unzip` then strip the 32-hex id suffix from names; Evernote `.enex` -> the `evernote2md` converter (single binary from its GitHub releases; ask first) or per-note HTML through `pandoc -f html -t gfm`; `.docx` -> `pandoc -t gfm`.

## 3. Procedure
1. Audit (read-only):
   ```bash
   python3 <skill_dir>/scripts/kb_audit.py $P/kb --report $P/audit.md
   ```
   Reports counts, notes without title/frontmatter, broken `[[wikilinks]]` and relative md links, orphans (no inbound links), exact duplicates (same content hash), likely duplicates (same normalized title), empty notes, and a tag census. Read `audit.md`, not the whole vault.
2. Propose a plan in `$P/PLAN.md`: target folder tree, naming rule (`kebab-case.md` or `YYYY-MM-DD-title.md` for journals), tag vocabulary (10-30 tags, lowercase, no synonyms), list of merges and moves. Get approval for moves/merges/renames.
3. Normalize frontmatter on every note (keep existing keys):
   ```yaml
   ---
   title: Clear human title
   tags: [area/health, type/howto]
   created: 2025-03-04
   updated: 2026-11-11
   source: optional URL or origin
   ---
   ```
   Use file mtime (`stat -c %y`) or git history for dates when missing; never invent content.
4. Apply moves with `git mv` (history kept), one commit per step. Then rewrite links that pointed to old paths; rerun the audit until broken links are 0 or listed as intentional.
5. Merge duplicates: keep the longest/newest version, append unique paragraphs from the other under `## Merged from <name>`, leave a redirect line in the removed note only if the tool needs it. Never merge notes with conflicting facts silently; list them for the user.
6. Index: `python3 <skill_dir>/scripts/kb_audit.py $P/kb --write-index` creates `INDEX.md` (by folder, then by tag). Add a `README.md` with conventions (where new notes go, naming, tags).
7. Search (pick one): `rg -i --type md '<term>' $P/kb` for the user on the server; a static site with MkDocs (`uv venv -q $P/.venv && uv pip install -q --python $P/.venv/bin/python mkdocs-material`, then `$P/.venv/bin/mkdocs build`) served privately per `vps-deploy-caddy` with auth; or embeddings via `rag-pipeline-build` for question answering.
8. Keep it tidy (optional): a weekly scheduled job that runs the audit and writes `audit.md` changes to outputs, never auto-moves files.
9. Deliver: `cd $P && tar czf ~/synus/outputs/$S/kb-organized-$(date +%F).tar.gz kb` plus `audit.md` and `PLAN.md`.

## Definition of done
- Same number of notes as the original minus approved merges (`find kb-original -name '*.md' | wc -l` vs `kb`); no content lost (`git log --stat` shows only intended changes).
- Broken links 0 (or each remaining one explained); every note has a title and at least one tag.
- `INDEX.md` and `README.md` present; opens correctly in the user's tool (check a wikilink and an image embed).
- Original copy kept until the user confirms they are happy.

## Pitfalls
- Obsidian resolves `[[Note]]` by filename anywhere in the vault; renames break links in other tools. Rewrite links after every rename.
- Attachments (`assets/`, `_resources/`) move with notes or embeds break; update `![[img.png]]` and `![](img.png)` paths.
- Non-ASCII and spaces in filenames: quote paths in shell, use `find -print0 | xargs -0`.
- Do not reformat whole notes (line wraps, heading levels) unless asked: it ruins diffs and personal style.
- Hidden folders (`.obsidian/`, `.trash/`) are tool config; leave them alone.

## Safety
- Notes may hold personal, health or financial data and even passwords. If you spot credentials, do not copy or print them; tell the user which file contains one and suggest moving it to the vault (Synus Settings -> Env) and rotating it.
- Never publish a knowledge base or expose a search site without auth unless the user explicitly asks; public is `ask_first`.
- Ask before deleting anything; prefer moving to `Archive/` over deletion. Keep the original copy and git history.
- Respect copyright for clipped web articles: keep source links, do not republish them.
