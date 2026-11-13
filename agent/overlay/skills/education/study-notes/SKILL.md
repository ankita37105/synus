---
name: study-notes
description: "Turn lectures, textbook chapters, slides, PDFs, web pages or a topic into clear study notes for revision: structured outline, definitions, worked examples, a one-page cheat sheet, common mistakes, self-test questions and flashcards. Use for exam prep and revision."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [study-notes, revision, exam, notes, cheat-sheet, flashcards, study, studying, lecture-notes]
    related_skills: [quiz-and-flashcard-generator, summarize-document, step-by-step-tutor, lesson-plan-builder]
---

# Study notes

Use when a student wants notes to learn or revise from: "make notes from this chapter", "revision notes for my exam", "cheat sheet for X", "help me study this lecture".

## Step 1. Inputs (infer, ask only if blocking)
- **Source:** uploaded files (`read_file`: PDF, DOCX, slides, TXT), URL (`fetch_url`), pasted notes, or a topic only. The user's material is the source of truth; with a topic only, use reliable knowledge and say which curriculum/level you assumed.
- **Course, level and exam:** e.g. "A-level Biology", "1st-year uni stats", "AWS SAA cert". Exam format matters (MCQ, essay, problem-solving, open book).
- **Output:** full notes (default), cheat sheet only, or both; any page limit for an allowed crib sheet.
Read the whole source before writing; for long PDFs read all parts and note page numbers.

## Step 2. Map the content
List 5-15 learning objectives / key concepts in syllabus order. Mark each: must-know (core, likely examined), should-know, nice-to-know. Spend space accordingly.

## Step 3. Write the notes (this structure)
1. **Title + scope** - course, topic, source(s), one-line "what this is about".
2. **Big picture** - 3-5 sentences or a simple text diagram showing how the concepts connect.
3. **Sections per concept**, each with:
   - **Key idea** in one or two plain sentences.
   - **Definitions** - term in bold, precise definition, the exam-ready wording if the source gives one.
   - **How it works / steps / formula** - formulas with every symbol defined and units; processes as numbered steps.
   - **Example** - one worked example or real case; for maths/science show every step and check the answer.
   - **Common mistakes** - misconceptions and traps examiners use.
   - **Link** - how it connects to another concept.
   - Source location in brackets, e.g. `(slides 12-15)`, `(ch. 4.2, p. 88)`.
4. **Comparison tables** where things are easily confused (mitosis vs meiosis, TCP vs UDP).
5. **Mnemonics** only where they genuinely help.
6. **Cheat sheet** - one page: key formulas, definitions, dates, steps, tables; terse, no prose.
7. **Self-test** - 8-15 questions mixing recall, application and one exam-style question, answers in a separate section at the end.
8. **Flashcards** - 10-30 Q/A pairs, one idea per card, question on the front (not a heading), answer under about 20 words. For a full Anki deck or a larger quiz, use `quiz-and-flashcard-generator`.
9. **Revision plan** (if exam date given) - spaced review schedule (day 1, 3, 7, 14...) with which sections to revisit.

## Quality rules
- Accurate first: every fact, formula and answer checked against the source; do not add outside claims when the user gave material, unless marked "Extra:".
- Condense, don't copy: paraphrase in short sentences; quotes only for exact definitions the exam expects.
- Scannable: headings, bold key terms, short bullets, tables; no walls of text.
- Active learning: questions and examples, not just facts. Prefer "why/how" understanding over trivia.
- Match the level and the user's language; define jargon once.
- Practice material only; do not help answer a live graded exam.

## Example section (shape only)
```
## 2. Osmosis  (ch. 3.4, p. 61)
**Key idea:** water moves across a partially permeable membrane from high to low water potential.
- **Water potential (psi):** tendency of water to move; pure water = 0 kPa, solutions are negative.
- **Steps:** ...
- **Example:** potato cylinder in 0.5 M sucrose loses mass because...
- **Common mistake:** saying "water moves to where there is less water" - say "lower water potential".
- **Link:** explains plasmolysis (section 3).
```

## In Synus cloud (no shell)
- Read sources only with `read_file` / `fetch_url` (`view_image` for diagrams or photographed notes). Skip pdftotext, pandoc, Python and Anki export steps.
- Notes: `create_file kind=docx` (printable, default) or `kind=pdf` / `kind=md`; `content` is Markdown using the structure above (`#` title, `##` per concept, tables, bullets). Name it `<topic>-study-notes`.
- Cheat sheet as a separate file when asked: `create_file kind=pdf` with Markdown, compact headings and tables.
- Flashcards for import into Anki/Quizlet: `create_file kind=csv` with CSV text, header `front,back,tags` (quote fields containing commas). A `.apkg` needs a server run with `quiz-and-flashcard-generator`.
- Give a short chat preview (big picture + section list) and offer a quiz next.

## On servers (with a shell)
Same structure; you may extract text with `pdftotext`, convert with `pandoc notes.md -o notes.docx`, and build an Anki deck via `quiz-and-flashcard-generator`'s `build_deck.py`.
