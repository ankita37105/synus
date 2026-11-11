# Workflow: research paper summary pack

**Purpose:** turn a set of papers (PDFs, DOIs, or a topic) into a structured summary pack: per-paper cards, a cross-paper synthesis, and a reading list.
**Skills:** web-research-report, biology-literature-review (biomedical), source-verification, docx-pdf-xlsx-generation, plan-and-execute, progress-reporting.
**Trigger:** on demand.

## Inputs
Papers (files the user placed on the server, DOIs, or a topic and date range); the question the pack serves; audience and technical level; number of papers (default 5-15); output format (md, docx, pdf). Only open-access or user-supplied full texts; say when only an abstract was available.

## Steps
1. **Set up**: `~/synus/projects/<slug>/` with `BRIEF.md` (question, scope, inclusion criteria). For a topic, find candidates, list them with reasons, and confirm the list if it exceeds the batch size.
2. **Per-paper cards**: delegate one subagent per paper (or per 2-3 short ones) with a self-contained brief and a fixed template: citation, question, method, sample or data, key results with numbers, limitations, relevance, quote with page. "Not stated" instead of guessing; mark abstract-only.
3. **Verify**: spot-check each card against the paper: every number and quote, plus one random claim. Check for retraction or later correction, and whether a preprint is peer reviewed.
4. **Synthesize**: agreements, conflicts, gaps, strength of evidence (study design, sample size, bias), and what it means for the question. Use `source-verification` rules for key claims.
5. **Assemble**: `pack.md` with answer first, comparison table, per-paper cards, reading order, glossary; convert to the requested format (`docx-pdf-xlsx-generation`) and confirm it opens.
6. Place in `~/synus/outputs/<slug>/`.

## Checkpoints (stop and ask)
- Before downloading paywalled papers or using credentials for publisher sites (only with the user's vault login, for their own access).
- Before including content copied at length; summarize and quote briefly only.
- Before presenting medical or legal conclusions as advice; keep them informational.

## Definition of done
Every paper has a verified card; every number traceable to a page or table; the synthesis states confidence and limits; unverifiable items flagged; file opens.

## Report
Answer in 3 lines; papers included (count, abstract-only count); confidence; top caveat; file paths; suggested next papers.
