---
name: document-redline-compare
description: "Compare two versions of a contract or policy (.docx, .pdf, .md, .txt) and produce a redline plus change summary. Use when reviewing edits."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [legal, redline, diff, compare, docx, pdf, track-changes]
    related_skills: [contract-drafting-assistant, privacy-policy-and-terms-generator]
---

# Document redline compare

Use when the user has two versions of a document (their draft vs the counterparty's markup, old vs new policy, v3 vs v4) and wants to see exactly what changed and whether any change matters.

**Not legal advice.** The diff is mechanical and exact; your commentary on what changes mean is informational. Recommend a lawyer for material changes.

## 1. Inputs to ask for
- The two files (original first, revised second) and where they are. Files the user uploads land in the project dir; do not fetch from links in emails without checking the URL with the user.
- Which side the user is on and what they care about (money, liability, IP, termination, data).
- Output wanted: HTML redline (default), markdown, or a Word document with tracked changes.

## 2. Procedure
```bash
slug=<slug>; P=~/synus/projects/$slug; O=~/synus/outputs/$slug; mkdir -p "$P" "$O"
command -v pdftotext || echo "PDF input needs poppler-utils: sudo apt-get install -y poppler-utils (ask first)"
python3 <skill_dir>/scripts/redline.py original.docx revised.docx -o "$O/redline.html" --summary "$O/changes.md"
```
`redline.py` (stdlib only) reads .docx (paragraph text from `word/document.xml`), .pdf (via `pdftotext -layout`), .md and .txt; aligns paragraphs; marks word-level insertions/deletions; and writes a self-contained HTML redline plus a markdown list of changed paragraphs with counts. Exit 0 = identical, 1 = differences found, 2 = error.

Then:
1. Read `changes.md` (not the whole HTML) and classify each change: **substantive** (obligations, amounts, dates, caps, scope, IP, termination, governing law, defined terms) vs **editorial** (typos, formatting, numbering).
2. Check knock-on effects: changed defined terms and their uses, renumbered clause cross-references, deleted clauses that others depend on.
3. Write `$O/review.md`: table of substantive changes (clause, before, after, effect for the user, suggested response: accept / reject / counter), then a one-line note on editorial changes.

Word output: `pandoc "$O/redline.html" -o "$O/redline.docx"` keeps the strike-through/underline marks as formatting, not live tracked changes. If the user needs real tracked changes to accept/reject, tell them to use Word "Review > Compare" or LibreOffice "Edit > Track Changes > Compare Document" on the two originals; that step is GUI-only.
For quick text-only checks: `git diff --no-index --word-diff=color a.md b.md`.

## Quality bar / definition of done
- Both inputs extracted with no empty result (`wc -w` sanity check; a scanned PDF yields ~0 words, then OCR with `ocrmypdf` / `tesseract` first and say so).
- Every substantive change appears in review.md with its clause reference; numbers and dates quoted exactly.
- Spot-check 2-3 changes against the source files, since alignment can mis-pair heavily rewritten sections.
- Summary leads with the count and the top 3 changes that matter to the user.

## Pitfalls
- PDF text extraction breaks lines and hyphenates; compare against the .docx if one exists. Headers/footers/page numbers create noise; ignore or strip them.
- Text-only diffs miss formatting-only changes (bold, tables, footnotes, comments, images, embedded tracked changes). Say what the tool cannot see.
- Moved clauses show as delete + insert; note likely moves when the same text appears in both.
- Accepting or rejecting tracked changes in the user's master file is irreversible in practice: work on copies.

## Safety
- Never send the redline or review to the counterparty, or upload the documents to online diff services, without explicit approval; contracts are confidential.
- Do not include vault secrets or unrelated personal data in outputs or logs.
