---
name: summarize-document
description: "Summarize an article, web page, PDF, report, paper, book chapter or uploaded document into a layered summary: one-line TL;DR, key points, section details, and exact quotes with page/section locations. Use for 'summarize this', 'tldr', 'key takeaways', 'what does this say'."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [summarize, summary, tldr, key-points, article, pdf, chapter, takeaways, digest, document]
    related_skills: [study-notes, quiz-and-flashcard-generator, source-verification, web-research-report, docx-pdf-xlsx-generation]
---

# Summarize a document

Use when the user gives a URL, an uploaded file (PDF, DOCX, TXT, MD, CSV/XLSX, slides) or pasted text and wants to know what it says without reading all of it.

## Step 1. Get the text
- **URL:** `fetch_url` once. If the page is a landing page, cookie wall or a link list, find the actual article/PDF link and fetch that. Do not bypass paywalls or logins; if you only get a teaser, say so and summarize only what you saw.
- **Upload:** `read_file`. For long PDFs read every part (follow any pagination/offset the tool offers) before writing; never summarize from the first pages alone. Note page numbers as you go.
- **Pasted text:** use it directly.
- If the text is unreadable (scanned image PDF, empty extraction), say so and, if images are available, use `view_image` on page images; otherwise ask for a text version.

## Step 2. Understand before compressing
Note for yourself: document type (news, paper, report, contract, chapter, opinion), author/publisher and date, the purpose (inform, argue, sell, instruct), the structure (headings or natural parts), and the main claim. Ask only if truly blocking; otherwise infer the reader's goal from the request ("for a meeting", "for my exam", "is it worth reading").

## Step 3. Write the layered summary
Default length: about 10% of the source, capped near 600 words for normal docs; shorter if the user said "tldr" or "quick". Use this order:

1. **TL;DR** - one sentence, under 30 words, stating the main point (not "This article discusses...").
2. **Key points** - 3-7 bullets, most important first. Each bullet is a full claim with the concrete detail (number, name, date, finding). Include the conclusion/recommendation.
3. **Details by section** - short headed paragraphs or bullets following the source's structure (or Background / Method / Findings / Implications for papers; Parties / Obligations / Dates / Risks for contracts). Include figures and caveats.
4. **Notable quotes** - 2-5 short exact quotes (one sentence each) with location: `"..." (p. 12)` or `(section 3.2)` or `(paragraph 4)` for web pages. Copy verbatim; if unsure of exact wording, paraphrase and do not use quote marks.
5. **What's missing / caveats** (when relevant) - limitations, bias, sample size, what the author does not address, date sensitivity.
6. **Source line** - title, author, publisher, date, URL or file name.

Optional add-ons when asked or clearly useful: action items, glossary of terms, "questions this raises", comparison with another doc, a "should I read it in full?" verdict.

## Quality rules
- Faithful: never add facts, numbers or conclusions not in the source. Separate the author's claims from your commentary ("The author argues..." vs "Note:").
- Keep numbers, units, names and dates exactly; keep hedges ("may", "in mice", "preliminary").
- Proportional: give space according to the source's emphasis, not what is easiest to summarize.
- Plain language; define jargon once. Match the user's language.
- For opinion or contested pieces, state the stance and the strongest counterpoint the piece acknowledges.
- Multiple documents: summarize each briefly, then a synthesis section (agreements, disagreements, gaps).
- Copyright: summaries are much shorter than the source and in your own words; keep quotes few and short.

## Example (shape only)
```
**TL;DR:** A 12-week trial found the four-day week cut burnout scores 30% with no drop in revenue across 61 UK firms.

**Key points**
- 56 of 61 firms kept the policy after the trial (p. 4).
- Revenue was flat to slightly up (+1.4% weighted average) (p. 18).
- ...

**Details**
*Method* - ...
*Findings* - ...

**Quotes**
- "The results exceeded our expectations." (p. 6)

**Caveats** - self-selected firms; no control group.
**Source** - "The Results Are In", Autonomy, Feb 2023, <url>
```

## Deliver
- Short documents or a quick ask: answer in chat; no file.
- Long sources or when the user wants something to keep/share: also produce a file (see below) and give a 3-line chat preview.

## In Synus cloud (no shell)
- Get text only with `fetch_url` / `read_file` (and `view_image` for scanned pages). Skip `pdftotext`, `pandoc`, Python or any shell extraction step.
- Output file: `create_file` with `kind=md` (default) or `kind=docx` / `kind=pdf` when the user wants a document; `content` is the Markdown summary above (headings `#`/`##`, bullets, quotes as `>` blocks with locations). Name it `<short-title>-summary`.
- Summaries of several docs in a comparison grid: `create_file kind=xlsx` with a markdown table (columns: Document, TL;DR, Key findings, Date, Source).
- For study use, offer `study-notes` or `quiz-and-flashcard-generator` next.

## On servers (with a shell)
You may extract with `pdftotext -layout in.pdf src.txt` or pypdf, and convert with `pandoc summary.md -o summary.docx`. Same summary structure and rules.
