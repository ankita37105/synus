---
name: faq-and-help-center-builder
description: "Turn tickets, docs and policies into an FAQ or searchable help-center site (MkDocs, static), with FAQ schema, and deploy it."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [customer-support, faq, help-center, knowledge-base, mkdocs, static-site, schema-org]
    related_skills: [support-macro-library, ticket-triage-and-tagging, technical-documentation, vps-deploy-caddy, on-page-optimization, translation-and-localization]
---

# FAQ and help-center builder

Use when the user wants an FAQ page, knowledge base or help center so customers can self-serve, or wants an existing one reorganized, filled in, or moved to a self-hosted site.

## 1. Ask for (once, then proceed with defaults)
- Product and audience; languages; brand colors/logo if a site is wanted.
- Sources: existing FAQ/docs URLs, policy pages, macros, a ticket export (CSV/JSON) to mine for real questions.
- Output: (a) a single FAQ page/section as Markdown/HTML to paste into their site, or (b) a standalone help center. Default: (b) with MkDocs Material, hosted on the VPS under a subdomain they choose.
- Who signs off on facts (refund windows, prices, SLAs). Unknown facts stay as visible `TODO` notes, never guesses.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug>
cp <uploads> $P/raw/ && chmod 600 $P/raw/*
cd $P && git init -q && printf 'raw/\nwork/\nsite/\n' > .gitignore
uv init --no-readme -q && uv add mkdocs-material pandas     # or: python3 -m venv .venv && .venv/bin/pip install mkdocs-material pandas  (Ubuntu 24.04 blocks pip --user, PEP 668)
uv run mkdocs new .        # creates mkdocs.yml + docs/
```
Fetching existing public pages: `curl -sL <url> | uv run --with html2text html2text` (or `uv add trafilatura`), respecting robots.txt (`web-scraping-respectful`). Private admin pages need a vault login and the user's OK.

## 3. Procedure
1. Collect questions. From tickets: normalize subjects/first messages, group by intent (keywords or `ticket-triage-and-tagging` tags), count. From docs/macros: list what is already answered. Output `work/questions.csv` (`question, intent, ticket_count, source, answer_source`).
2. Pick and phrase. Keep questions customers actually ask, in their words ("Where is my order?" not "Order tracking functionality"). Merge duplicates; rank by ticket volume. Typical start: 20-60 articles in 4-8 categories (Getting started, Account & login, Billing & refunds, Orders & shipping, Troubleshooting, Privacy & security).
3. Write each article as `docs/<category>/<slug>.md`:
   - Title = the question. First sentence = the direct answer.
   - Then steps (numbered), screenshots only if they will be maintained, and a "Still stuck?" line with the contact route.
   - Front matter or a footer comment with `source:` (policy URL/doc) and `reviewed:` date, so facts are traceable.
   - 50-300 words; one topic per article; link related articles.
4. Site config (`mkdocs.yml`): `theme: {name: material, features: [search.suggest, search.highlight, navigation.sections, navigation.instant]}`, `plugins: [search]`, `markdown_extensions: [admonition, toc, attr_list, pymdownx.details, pymdownx.superfences]`, `site_url:` set to the final URL. Add `nav:` by category, most-asked first.
5. FAQ structured data (for single FAQ pages): emit JSON-LD `FAQPage` with `mainEntity` Question/acceptedAnswer pairs that match the visible text exactly; validate JSON with `python3 -m json.tool`. Note that search engines show FAQ rich results only for some sites; do not promise them.
6. Build and check:
   ```bash
   uv run mkdocs build --strict            # fails on broken internal links / warnings
   python3 -m http.server 8765 -d site --bind 127.0.0.1 > ~/synus/logs/<slug>-preview.log 2>&1 & PID=$!
   uv run --with linkchecker linkchecker --no-warnings http://127.0.0.1:8765/ ; kill $PID
   ```
   Also grep for leftover `TODO` and check reading level (`textstat`, aim ~grade 8).
7. Deploy (ask first: it is public): static files from `site/` behind Caddy (`vps-deploy-caddy`), e.g. `file_server` root at `~/synus/projects/<slug>/site`. Give DNS records to the user; verify with `curl -sI https://<host>` and one article URL. Or hand over `site/` zipped in `~/synus/outputs/<slug>/` for their own host.
8. Maintenance (if asked): a monthly scheduled job that re-mines new tickets, lists top unanswered intents and stale `reviewed:` dates (> 6 months), and reports; it drafts but never publishes without approval.

## 4. Definition of done
- `mkdocs build --strict` passes; link check clean; search works on the built site.
- Top ticket intents covered (state the % of ticket volume covered), each article answers in its first sentence and cites its source.
- Every policy fact matches the user's source or is flagged `TODO` in a list for them.
- Deliverable path or live URL given, plus how to edit and rebuild (in README.md).

## Pitfalls
- Writing from the company's view instead of the customer's question.
- Duplicating policy text in many articles; link one canonical policy article instead.
- Screenshots that go stale; prefer text steps.
- `site_url` unset breaks canonical links and the sitemap.
- Copying a competitor's help center text: do not; write original content.

## Safety
- Never publish customer names, emails, order numbers or ticket text; anonymize examples.
- Publishing, DNS changes and opening ports need the user's approval first. Never print vault credentials used to read a private CMS.
- Legal/policy articles (refunds, warranties, privacy) are informational, not legal advice; recommend the user's counsel review them, and do not claim compliance with a law you have not verified.
