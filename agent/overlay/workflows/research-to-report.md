# Workflow: research to report

**Purpose:** answer a question with sourced evidence and deliver a document.
**Skills:** web-research-report, source-verification, docx-pdf-xlsx-generation, charts-and-visualization, plan-and-execute (and biology-literature-review for biomedical topics, competitor-research for market topics).
**Trigger:** on demand.

## Inputs
The question, decision it feeds, audience, depth, deadline, preferred format (md, docx, pdf), regions/date range.

## Steps
1. Create `~/synus/projects/<slug>/` with `BRIEF.md` (question, scope, exclusions, assumptions). Ask one batched question only if scope is truly ambiguous.
2. Split into 3-6 sub-questions. Spawn one subagent per sub-question with a self-contained brief: sources to prefer, required output (claim, quote or number, URL, publisher, date), "not found" instead of guessing.
3. Collect results in `notes/`. Merge, dedupe, and resolve conflicts.
4. Verify each key claim (2 sources or 1 primary); open every cited URL yourself for the claims that matter; recompute numbers; drop or flag the unverified.
5. Draft the report (answer first), add charts or tables if they clarify, label confidence.
6. Self-review against BRIEF.md: does it answer the question, are all citations real and opened, are limits stated.
7. Convert to the requested format and verify the file opens; place in `~/synus/outputs/<slug>/`.

## Quality bar
Every number sourced; contradictions shown; no invented references; date and access date on sources; limits and unsearched areas stated.

## Report
The answer in 3 lines, file paths, overall confidence, top caveat, suggested follow-up research.
