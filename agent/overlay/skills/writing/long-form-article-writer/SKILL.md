---
name: long-form-article-writer
description: "Research, outline, draft and edit a sourced long-form article (1,500-5,000 words). Use for blog posts, essays, guides and reports."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [writing, article, blog, essay, research, editing, markdown, citations]
    related_skills: [technical-documentation, translation-and-localization, docx-pdf-xlsx-generation]
---

# Long-form article writer

Use when the user wants a finished piece of writing to publish: a blog post, guide, essay, newsletter issue, white paper or report. For SEO keyword strategy, pair it with the seo skills. For docs about software, use `technical-documentation`.

## 1. Inputs to ask for (one message, then start)
- Topic and the one claim or question the piece answers.
- Audience (who, what they already know) and goal (inform, persuade, teach, rank for a keyword).
- Length, tone and voice (a past article as a sample helps), and language.
- Sources the user wants used or avoided; whether citations or links are required.
- Output format (Markdown, HTML, DOCX, PDF) and where it will be published.
Choose sensible defaults for anything else and record them in the brief.

## 2. Set up
```bash
SLUG=<slug>; P=~/synus/projects/$SLUG; mkdir -p $P/sources $P/drafts ~/synus/outputs/$SLUG
cd $P && git init -q
```
Write `brief.md`: thesis, audience, goal, length, tone, must-cover points, claims to avoid, deadline.

## 3. Research
- Collect 5-15 sources. Prefer primary sources (papers, official docs, datasets, filings) over aggregators. Respect robots.txt and site terms; never bypass paywalls.
- Save each source as text with its URL and access date:
  ```bash
  uv tool install trafilatura        # or: pipx install trafilatura
  trafilatura -u "https://example.org/page" > sources/01-example.txt
  ```
- Keep `sources/notes.md`: one line per fact as `fact | source URL | short quote or page`. Every number, date, quote and name in the draft must trace to a line here.

## 4. Outline, then draft
1. `drafts/outline.md`: working title, hook, thesis sentence, 4-8 H2 sections (each with its one point and evidence), conclusion with a takeaway or call to action.
2. Draft section by section into `drafts/v1.md`. Lead each section with its point, then evidence, then what it means for the reader. Concrete examples beat abstractions.
3. Cite inline as Markdown links or footnotes (`[^1]`) with a Sources list at the end.
4. Write the intro and title last. Offer 3 title options and a 150-160 character meta description.

## 5. Edit pass (separate from drafting, into `drafts/v2.md`)
- Cut 10-20%: throat-clearing openers, hedges, repeated points, cliches.
- One idea per paragraph; paragraphs under ~5 lines; vary sentence length; prefer active voice.
- Read the headings alone: they should tell the story.
- Run the helpers:
  ```bash
  S=$(find ~ -path '*long-form-article-writer/scripts/text_stats.py' 2>/dev/null | head -1)
  python3 "$S" drafts/v2.md                 # words, reading time, readability, long sentences, repeats
  npx --yes write-good drafts/v2.md          # passive voice, weasel words (advisory only)
  # spelling: sudo apt install hunspell hunspell-en-us ; hunspell -l -d en_US drafts/v2.md | sort -u
  ```
- Fact-check pass: re-check every claim against `sources/notes.md`. Remove what you cannot source, or label it clearly as opinion.

## 6. Deliver
```bash
cp drafts/v2.md ~/synus/outputs/$SLUG/$SLUG.md
pandoc drafts/v2.md -o ~/synus/outputs/$SLUG/$SLUG.docx                            # apt install pandoc
pandoc drafts/v2.md -s -o ~/synus/outputs/$SLUG/$SLUG.html --metadata title="<Title>"
git add -A && git commit -qm "article v2"
```
Summary: title, word count, reading time, output paths, open questions for the user.

## Quality bar (definition of done)
- Answers the brief; thesis is clear in the first 150 words.
- Word count within 10% of target; readability fits the audience.
- Every factual claim sourced; links resolve (`curl -sIL -o /dev/null -w '%{http_code} %{url_effective}\n' <url>`).
- No placeholders, no duplicated paragraphs, consistent heading style.
- Original wording: no long passages copied from sources; quotes short, marked and attributed.

## Pitfalls
- Inventing statistics, studies, quotes or URLs. If no source exists, say so instead.
- Generic advice listicles. Add specifics: numbers, names, steps, worked examples.
- Long intros that bury the point.
- Ignoring the user's voice sample.

## Safety and ethics
- Do not publish, post or email the article yourself; deliver files. Publishing is public-facing: ask first unless the permission rules say otherwise.
- No plagiarism, no academic work meant to be submitted as the user's own for grading, no fake reviews or astroturfing, no defamatory claims about real people.
- Health, legal and financial topics are informational: cite authoritative sources, include a "not professional advice" note, and recommend a professional.
- If a CMS login is needed, use the vault entry by label only; never print secrets.
