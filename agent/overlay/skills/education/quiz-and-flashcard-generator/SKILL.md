---
name: quiz-and-flashcard-generator
description: "Generate quizzes and flashcard decks (Anki .apkg, CSV, Markdown) from a topic or source material. Use for revision, tests or study aids."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [education, quiz, flashcards, study, exam, anki, spaced-repetition, assessment, csv]
    related_skills: [lesson-plan-builder, step-by-step-tutor, docx-pdf-xlsx-generation, source-verification]
---

# Quiz and flashcard generator

Use when the user wants practice questions, a test with an answer key, or a flashcard deck from a topic, notes, a PDF or a web page.

## 1. Inputs to ask for
- Source: topic only, or material (file path, PDF, URL, pasted notes). The user's material is the source of truth.
- Audience level and purpose (revision, graded test, self-study).
- Count and mix: e.g. 20 items of MCQ / true-false / short answer / cloze.
- Output: Anki `.apkg` (default for flashcards), CSV (imports into Anki, Quizlet, spreadsheets), Markdown quiz + separate answer key (printable via pandoc).

## 2. Procedure
1. Project dir `~/synus/projects/<slug>/`. Extract source text:
   - PDF: `pdftotext -layout in.pdf src.txt` (apt `poppler-utils`), or `uv run --with pypdf python -c "import pypdf,sys;print('\n'.join(p.extract_text() or '' for p in pypdf.PdfReader(sys.argv[1]).pages))" in.pdf > src.txt`.
   - Web page: fetch once, respect robots.txt and the site's terms; no paywalled or login-only content unless it is the user's own account and they asked.
2. List 5-15 key concepts or objectives; spread items across them and across levels (recall, apply, analyse).
3. Write items into `items.json` (schema below). Rules:
   - One idea per card; the front is a question, not a heading. Cloze uses `{{c1::term}}`.
   - MCQ: exactly one correct answer, 3 plausible distractors drawn from real misconceptions, similar lengths, no "all of the above", no grammatical giveaways.
   - Each item gets an `explanation` and, when from a source, a `source` (page/section/URL).
   - Maths/science answers: verify with `step-by-step-tutor` (SymPy/pint) before export.
4. Self-review: check every answer against the source, drop duplicates and ambiguous items.
5. Export with this skill's helper (`<skill_dir>/scripts/build_deck.py`; it validates the JSON and shuffles MCQ options reproducibly):
   ```bash
   O=~/synus/outputs/<slug>
   python3 <skill_dir>/scripts/build_deck.py items.json --out "$O" --title "<Deck title>"                              # CSV + quiz.md + answer_key.md (stdlib)
   uv run --with genanki python <skill_dir>/scripts/build_deck.py items.json --out "$O" --title "<Deck title>" --apkg  # + Anki deck
   pandoc "$O/quiz.md" -o "$O/quiz.docx" && pandoc "$O/answer_key.md" -o "$O/answer_key.docx"                        # printable
   ```
6. Report counts per type and concept, plus the file paths.

### items.json schema
```json
[
  {"type": "basic", "front": "What organelle makes most of a cell's ATP?", "back": "Mitochondrion", "explanation": "Site of aerobic respiration.", "tags": ["biology"], "source": "notes p.3"},
  {"type": "mcq", "front": "2x + 3 = 11. What is x?", "options": ["3", "4", "5", "7"], "answer": 1, "explanation": "2x = 8, so x = 4."},
  {"type": "cloze", "front": "Water boils at {{c1::100}} degrees C at sea level."},
  {"type": "tf", "front": "Light travels faster in glass than in a vacuum.", "answer": false, "explanation": "n > 1 in glass."}
]
```
`answer` for `mcq` is the 0-based index into `options`; for `tf` it is a boolean; `basic` uses `back`.

## 3. Quality bar (definition of done)
- Every answer checked against the source or verified computationally; when a source was given, no item needs information outside it.
- Every key concept has at least one item; difficulty mix matches the request.
- Script runs without validation errors; `.apkg` imports into Anki; CSV opens cleanly.
- Answer key is separate from the student version.

## 4. Pitfalls
- Trivia over understanding: prefer "why/how" and application items.
- Long backs (more than about 20 words): split the card.
- Ambiguous true/false statements; overused negatives ("Which is NOT...").
- Copying large passages of copyrighted text onto cards: paraphrase and cite.
- A new random Anki deck ID on each build creates duplicate decks; the script derives a stable ID from the title.

## 5. Safety
- Uploading to Quizlet, an LMS or Google Forms, or sharing publicly, is a public/account action: ask first. Use vault logins by label only and never print them.
- Do not produce answers for a live graded exam; practice material is fine.
- No student personal data in decks. Medical, legal or financial cards are study aids, not professional advice.
