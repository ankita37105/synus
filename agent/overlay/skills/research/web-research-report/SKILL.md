---
name: web-research-report
description: "Research a question on the web with parallel subagents and deliver a sourced, verified report with explicit confidence."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [research, report, research-report, research-summary, summary, brief, web, sources, citations, synthesis, deep-research, fact-check]
    related_skills: [source-verification, competitor-research, docx-pdf-xlsx-generation]
---

# Web research report

## In Synus cloud (no shell)
No subagents, shell or project folders: keep the brief, plan and notes in your working context and work the sub-questions yourself, one after another.
- Gather: several `web_search` phrasings per sub-question, then `fetch_url` every page you will cite (primary sources first); `read_file` for uploads. Keep a `claim | quote/number | URL | publisher | date` list. Only cite URLs you actually fetched.
- Short asks ("summarize", "brief me"): answer in chat with executive summary + key findings + sources; no file unless asked.
- Full report: `create_file kind=md` (default) or `kind=docx`/`kind=pdf` with the same Markdown in the section 5 structure (one `#` title, `##` sections, numbered Sources list with URL and access date, confidence labels). Comparison data the user may reuse: also `kind=xlsx` from a Markdown table.

## 1. Scope (write to `~/synus/projects/<slug>/BRIEF.md`)
The exact question, decision it feeds, audience, depth (1-page vs 15-page), date range, geography, what to exclude, format of deliverable. If ambiguous in a way that changes the search, ask once; otherwise state assumptions and go.

## 2. Plan
Break into 3-6 sub-questions that together answer the main one. For each: likely source types (official docs, filings, standards, peer-reviewed, reputable press, datasets), and search queries (several phrasings, plus site: and filetype:pdf operators).

## 3. Gather (parallel)
Delegate one subagent per sub-question (see SYNUS.md section 8). Brief each with: sub-question, required output = bullet findings, each with claim, exact quote or number, URL, publisher, publication date, access date. Tell them to return "not found" instead of guessing, and to keep notes in `notes/<n>.md`.
Solo: use web search then fetch pages; prefer primary sources; save raw excerpts to `sources/`.

## 4. Verify (see `source-verification`)
Every material claim needs 2 independent sources or one primary source. Check dates (is it current?), conflicts (report both sides), and numbers (recompute totals). Drop or flag anything unverified.

## 5. Write
Structure: Executive summary (answer first, 5-8 lines) -> Key findings (each with citation) -> Evidence by sub-question -> Disagreements and uncertainty -> Recommendations/next steps -> Sources list (numbered, with URL and access date) -> Method and limits.
Style: plain, specific, numbers with units and dates, no filler; confidence labels (high/medium/low) on key claims; separate fact from inference.

## 6. Quality bar
- Every number and quote traceable to a listed URL that you actually opened.
- No invented citations. If a source could not be opened, say so.
- Contradictory evidence is shown, not hidden.
- Report states what was not searched or could not be determined.

## 7. Deliver
`~/synus/outputs/<slug>/report.md` and, if asked, `.docx`/`.pdf` via `docx-pdf-xlsx-generation`. Final message: the answer in 3 lines, file path, confidence, top caveat.
