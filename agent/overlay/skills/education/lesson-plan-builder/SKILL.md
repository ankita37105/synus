---
name: lesson-plan-builder
description: "Build a lesson plan or unit (objectives, timed activities, materials, assessment) for a given audience. Use when asked to plan a class or course."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [education, lesson-plan, curriculum, teaching, pedagogy, docx, pdf]
    related_skills: [quiz-and-flashcard-generator, step-by-step-tutor, docx-pdf-xlsx-generation, web-research-report]
---

# Lesson plan builder

Use when the user wants a single lesson, a multi-week unit, a workshop agenda or a self-study plan. Output is a ready-to-teach document, not a list of ideas.

## 1. Inputs (ask once, then use sensible defaults)
- Topic and learners: age/grade or level, prior knowledge, class size, in-person or online.
- Length: minutes per session and number of sessions.
- Standard or syllabus to align to, if any (e.g. Common Core, NGSS, GCSE spec, CBSE, a university module outline). If the user names one, use its exact codes; never invent codes.
- Constraints: available materials/tech, accessibility needs (SEN/ELL), language.
- Output format: Markdown (default), DOCX, PDF or slides.

Defaults if unanswered: 45-60 min session, mixed-ability class of 25, no special equipment, Markdown + DOCX.

## 2. Procedure
1. Project dir: `~/synus/projects/<slug>/` with `README.md` (brief) and `NOTES.md` (decisions, sources, assumptions).
2. Write 2-4 measurable objectives with action verbs (Bloom: identify, explain, calculate, compare, design). Format: "By the end, learners can <verb> <content> <condition/criterion>." No "understand" or "know".
3. Plan backward: write the assessment first (exit ticket of 3-5 questions, or a performance task with a short rubric), then activities that build to it.
4. Structure each session; timings must sum exactly to the session length:
   - Hook / prior-knowledge check (5 min)
   - Direct instruction or worked example (10-15 min)
   - Guided practice (10-15 min)
   - Independent or group practice (10-15 min)
   - Exit check and recap (5 min)
5. For each block: what the teacher does, what learners do, materials, expected answers and common misconceptions, a differentiation note (support + stretch).
6. Facts beyond common knowledge: check a reputable source (`web-research-report`, `source-verification`) and cite it in a Sources section. Use only openly licensed or user-supplied media and note the licence (prefer CC BY / CC0, OpenStax, Wikimedia Commons).
7. Maths/science content: verify every worked example and answer key with `step-by-step-tutor` before including it.
8. Assessment material wanted: build it with `quiz-and-flashcard-generator`.
9. Render:
   ```bash
   mkdir -p ~/synus/outputs/<slug>
   command -v pandoc || sudo -n apt-get install -y pandoc     # if sudo is refused: uv run --with pypandoc_binary python -c "import pypandoc;pypandoc.convert_file('plan.md','docx',outputfile='plan.docx')"
   pandoc plan.md -o ~/synus/outputs/<slug>/plan.docx
   pandoc plan.md -s --metadata title="<Title>" -o ~/synus/outputs/<slug>/plan.html
   # weasyprint needs Pango: sudo -n apt-get install -y libpango-1.0-0 libpangoft2-1.0-0
   uv run --with weasyprint weasyprint ~/synus/outputs/<slug>/plan.html ~/synus/outputs/<slug>/plan.pdf   # PDF without LaTeX
   ```
   Slides: `pandoc slides.md -t revealjs -s -V revealjs-url=https://unpkg.com/reveal.js -o slides.html` or `npx -y @marp-team/marp-cli slides.md -o slides.pdf`.

## 3. Template
```markdown
# <Title> - <Audience>, <N> x <M> min
## Objectives            (measurable, 2-4)
## Standards             (exact codes, or "none specified")
## Prior knowledge / key vocabulary
## Materials
## Session plan
| Time | Teacher does | Learners do | Materials | Check for understanding |
## Differentiation       (support / stretch / accessibility)
## Assessment            (exit ticket + answer key or rubric)
## Homework (optional)
## Sources and licences
```

## 4. Quality bar (definition of done)
- Every objective is assessed somewhere; every activity serves an objective.
- Timings add up to the session length; transitions are realistic.
- Answer keys present and verified; likely misconceptions named.
- Reading level suits the audience; jargon defined at first use.
- Files are in `~/synus/outputs/<slug>/`; the summary lists them and the assumptions made.

## 5. Pitfalls
- Too much content for the time: cut, do not compress. One big idea per 45 min for younger learners.
- Vague objectives ("appreciate", "learn about") that cannot be checked.
- Activities needing tech or materials the user does not have.
- Invented standard codes, citations or statistics. If unsure, say so.
- Copyrighted worksheets or textbook pages pasted in: link or summarise instead.

## 6. Safety
- Do not collect or store student personal data (names, grades) beyond what the user supplies for this task; never put it in shared outputs.
- Practical/lab activities: include a risk note (PPE, supervision, hazardous materials) and tell the user to follow their institution's safety policy.
- Content for minors stays age-appropriate; flag sensitive topics and suggest checking school policy.
- Ask before publishing plans, uploading to an LMS, or emailing them. LMS logins come from the Env vault by label only; never print them.
