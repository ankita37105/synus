---
name: interview-question-bank
description: "Build a structured interview kit: competency questions, follow-ups, scoring anchors and scorecards tied to the job. Use for interview prep."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [hr, recruiting, interviews, structured-interview, scorecard, competencies]
    related_skills: [job-description-writer, resume-screening-rubric, onboarding-checklist, docx-pdf-xlsx-generation]
---

# Interview question bank

Use when the user needs interview questions, a full interview loop, scorecards, or a take-home/work-sample brief for a role. Structured interviews (same core questions, same anchors, independent scoring) predict job performance better and are fairer than unstructured chats. Informational only, not legal advice.

## 1. Ask for (once, then proceed)
- The JD or role brief (or run `job-description-writer`), and the screening rubric if one exists.
- Interview stages and length (e.g. 30-min screen, 60-min technical, 45-min values/team, work sample), and who interviews in each.
- 4-6 competencies to assess (derive from the JD outcomes if not given), and which stage owns each.
- Seniority, and any candidate-specific gaps from screening to probe.
- Output format: markdown, DOCX, a shared sheet for scorecards.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{kit,work} ~/synus/outputs/<slug>
(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q openpyxl   # only for the xlsx scorecard
# Ubuntu 24.04 blocks system pip (PEP 668). If uv is absent and venv creation fails, ask before `sudo -n apt-get install -y python3-venv`
```

## 3. Procedure
1. Competency map `$P/work/competencies.md`: for each competency, a one-line definition, why it matters for this role, the stage that assesses it, and 1/3/5 behavioural anchors ("1 = describes theory only; 3 = handled it independently with a clear result; 5 = led others, measurable impact, reflects on trade-offs").
2. For each competency write 3-4 questions, mixing:
   - Behavioural (past): "Tell me about a time you ..." with STAR follow-ups (situation, task, action, result, what you would change).
   - Situational (future): a realistic scenario from this job, not a brain-teaser.
   - Technical/role-specific: concrete problems at the right level; include what a strong answer covers and red flags.
   Add 2-3 probing follow-ups per question. Mark one question per competency as "core" (asked of every candidate in the same words).
3. Work sample (if useful): a task under 2-3 hours, close to real work, with clear evaluation criteria, given to all finalists. Do not ask for unpaid production work the company will use.
4. Assemble `$P/kit/interview-kit.md`: per stage, the intro script (who we are, format, time for candidate questions), ordered questions with timings, follow-ups, anchors, and closing script (next steps, timeline).
5. Scorecard per stage: competency, score 1-5, evidence notes (what the candidate said/did, not impressions), overall recommendation (strong no / no / yes / strong yes). Generate as markdown and, if asked, `~/synus/outputs/<slug>/scorecards.xlsx` with openpyxl via `$P/.venv/bin/python` (one sheet per stage, data validation 1-5 on score cells).
6. Debrief guide: each interviewer submits scores before discussion; discuss evidence per competency; decision owner and criteria stated in advance.
7. Export: `pandoc $P/kit/interview-kit.md -o ~/synus/outputs/<slug>/interview-kit.docx` if pandoc exists, else deliver markdown.

## Definition of done
- Every competency maps to a JD outcome and has at least one core question with 1/3/5 anchors.
- Each stage fits its time box (about 5-7 minutes per main question including follow-ups).
- No question in the bank touches a protected characteristic (checked with the list below).
- Kit and scorecards in `~/synus/outputs/<slug>/`; summary lists stages, competencies and owners.

## Pitfalls
- Brain-teasers and trivia do not predict performance; use job-relevant problems.
- Hypothetical-only questions reward eloquence; pair them with past-behaviour questions.
- Interviewers who skip the core questions or score after the debrief destroy comparability.
- "Culture fit" invites bias; assess specific values or behaviours ("gives direct feedback") instead.

## Safety
- Never include questions about age, birthplace, nationality/citizenship (beyond lawful "are you authorized to work in X"), race, religion, marital or family status, pregnancy or plans for children, health/disability (beyond whether they can perform essential functions with or without accommodation), sexual orientation, gender identity, union membership, arrest record, or salary history (banned in many places). Rules vary by jurisdiction; recommend HR/legal review. Not legal advice.
- Offer an accommodation line in invitations. Do not record interviews or run AI analysis on them without the candidate's informed consent (and ask the user first).
- Sending invites or questions to candidates is sending on the user's behalf: draft and ask first. Candidate notes are personal data: keep them in the project dir, mode 600.
