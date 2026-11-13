---
name: slide-deck-builder
description: "Plan and write a clear, persuasive slide deck (pitch deck, keynote, sales, board or class presentation) with a story arc, one idea per slide, short bullets and speaker notes, delivered as a PowerPoint .pptx via create_file kind=pptx."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [slides, deck, presentation, pitch-deck, keynote, powerpoint, pptx, slide-deck, speaker-notes]
    related_skills: [docx-pdf-xlsx-generation, landing-page-copy, single-file-web-page]
---

# Slide deck builder

Use when the user wants slides, a deck, a presentation, a pitch deck, a keynote, a PowerPoint or a .pptx. The deliverable is a 16:9 .pptx built from Markdown. A good deck is a story told one idea at a time; the slides support the speaker, the notes carry the detail.

## In Synus cloud (no shell)
- Do NOT run python-pptx, pip, LibreOffice or any shell step. Call `create_file` once with `kind: "pptx"`, `filename: "<topic>-deck.pptx"` (the file name stem becomes the deck title in file properties) and `content:` the whole deck as Markdown in the exact format below.
- Inputs: use `read_file` for uploaded briefs, csv/xlsx data, pdf/docx sources; `web_search` + `fetch_url` for facts you must cite; `view_image` to look at uploaded screenshots or logos (you can describe them, but cannot place images on slides).
- The renderer supports no images, charts, columns, colors or themes. Put numbers in a Markdown table or a big one-line stat instead of a chart; if a real chart is needed, also offer the data via `create_file kind=xlsx`.
- After creating, reply with a short summary (slide count, the arc in one line each) and do not paste the deck again.

On server (VPS) runs with a shell you may instead use python-pptx for custom layouts/images, but the Markdown route above is the default everywhere.

## The exact Markdown format create_file pptx expects
- **New slide**: every line `# Title` starts a new slide with that title. A line made only of dashes (`---`) also ends the current slide; if the next section begins with `## Heading`, that heading becomes its title. Simplest reliable style: `---` between slides, `# Title` at the top of each.
- **Never use `---` as a decorative rule**: any dashes-only line splits the slide. (Table separator rows like `|---|---|` are fine.)
- **Title slide**: the FIRST slide becomes a centered title slide only if it has a `#` title and at most 3 plain paragraphs (no bullets, tables or headings). Those paragraphs become the subtitle as plain text (bold/italic dropped). Use it for subtitle, presenter, date.
- **Body**: `- ` / `* ` bullets (indent 2+ spaces for a sub-bullet, shown with a dash), `1. ` numbered lists, plain paragraphs, `**bold**`, `*italic*`, `` `code` ``, `> quote` (italic grey), ` ``` ` code blocks, `### Subheading` (bold navy line inside the slide), and pipe tables (first row = blue header). Long tables are split across slides with the header repeated.
- **Speaker notes**: a line starting with `Notes:` (case-insensitive) begins the notes; everything after it up to the next `---` or `# Title` goes into the notes, not on the slide. Text may follow `Notes:` on the same line. Blank lines separate note paragraphs; markdown in notes is NOT rendered (write plain sentences, no `**`).
- **Auto-fit**: body text shrinks from 28pt to 18pt to fit; anything still too long spills onto an extra slide titled "Title (cont.)". If you see that risk, cut words; never rely on it.
- Max 200 slides. Content with no `#` heading and no `---` fails ("no slides found").

### Example (copy this shape)
```markdown
# Lumen: Energy Bills Users Can Read
Seed round, 2026
Priya Shah, CEO

Notes: Thank them for the time. One-sentence hook: we make energy bills understandable and save households 12 percent.

---

# Households overpay because bills are unreadable
- 68% of renters cannot explain their own bill [source]
- Average household overpays **$214 a year**
- Utilities have no incentive to fix it

Notes: Open with Maria's story, the landlord who paid two tariffs for a year. Pause after the 214 dollar number.

---

# One app that reads the bill for you
1. Snap a photo of any bill
2. Lumen flags errors and better tariffs
3. Switch in one tap

Notes: Demo here if live; otherwise walk the three steps.

---

# Traction in 6 months

| Metric | Jan | Jun |
|---|---|---|
| Active users | 1,200 | 18,400 |
| Monthly revenue | $3k | $41k |

Notes: Growth is organic, zero paid acquisition. Retention at month 3 is 61 percent.

---

# The ask: $2.5M to reach 250k households
- 18 months of runway
- Hires: 3 engineers, 1 partnerships lead
- Milestone: profitability in 2 regions

Notes: Close by restating the hook and asking for the next meeting.
```

## Step 1. Brief (infer, ask only if blocking)
Audience (investors, execs, customers, students), the ONE thing they should believe or do afterwards, time slot, and the facts you actually have. If little is given, make sensible assumptions and state them in your reply. Never invent metrics, customers, quotes or logos: use bracketed placeholders like `[MRR]`, `[customer quote]`.

## Step 2. Story arc before slides
Write the arc as a list of slide titles first. Each title is a full-sentence takeaway ("Churn halved after onboarding redesign"), not a label ("Results"). Reading only the titles should tell the whole story.
Pick the arc that fits:
- **Pitch deck (10-14 slides)**: title, problem, why now, solution, how it works/demo, market size, business model, traction, competition (table), go-to-market, team, financials/milestones, the ask, closing.
- **Persuasive / proposal**: situation, complication, resolution (SCR); then options, recommendation, cost/benefit, risks, next steps.
- **Update / board / QBR**: headline summary first (answer up front), KPIs table, wins, misses and why, decisions needed, next period plan.
- **Teaching / talk**: hook question, agenda, 3 core ideas (one section each with an example), recap, Q&A/resources.
- **Sales**: customer's pain in their words, cost of inaction, solution, proof (case study), pricing/options, next step.
Rule of thumb: about 1 slide per 1-2 minutes of talk time.

## Step 3. Write each slide
- **One idea per slide.** If a slide needs "and" in its title, split it.
- **At most 6 bullets, each under ~12 words**, parallel grammar, starting with the key word. No full paragraphs on slides; no sub-bullet trees deeper than one level.
- Lead with numbers that matter: one big stat beats five small ones. Bold only the single most important phrase per slide.
- Use a table for comparisons (competition, options, before/after, pricing tiers); keep it to 5 columns and about 8 rows.
- Use `### Subheading` to label two short groups on one slide (e.g. "Before" / "After") instead of nested bullets.
- Section dividers: a slide with just `# Part 2: How it works` and a one-line paragraph helps long decks.
- Cite sources briefly in a last bullet or in the notes ("Source: IEA 2025").
- End on action: the ask or next steps, never on "Thank you" or "Questions?" alone (add a closing line with contact or next step if you include one).

## Step 4. Speaker notes on every content slide
2-5 plain sentences per slide: what to say (not a repeat of the bullets), the transition to the next slide, the story or example to tell, and any numbers or caveats that did not fit on the slide. Write them in the presenter's voice, conversational, timed so all notes together match the slot.

## Step 5. Tone
Match the audience: investors want crisp claims with evidence; executives want the answer first; students want examples. Active voice, concrete nouns, no jargon stacks ("synergistic AI-driven platform"), no exclamation marks, consistent tense and capitalization (sentence case titles).

## Step 6. Check before create_file
- Titles alone tell the story; first slide qualifies as a title slide (no bullets on it).
- Every slide is separated by `---` and starts with `# Title`; no stray dashes-only lines.
- No slide over 6 bullets or ~60 words; tables within limits; nothing will spill into "(cont.)".
- Notes present, plain text, after the slide body.
- No invented facts; placeholders bracketed; sources noted.
- Slide count fits the time slot.
Then call `create_file` (kind pptx). If the user asked for a handout too, create a `docx` or `pdf` from the same content with notes as prose.
