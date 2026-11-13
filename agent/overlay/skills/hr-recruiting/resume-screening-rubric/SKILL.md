---
name: resume-screening-rubric
description: "For recruiters and hiring managers evaluating candidates: build a job-related weighted rubric, screen and score applicant resumes consistently with evidence notes, and draft a shortlist for human review. Not for job seekers."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [recruiter, hiring, screening, candidate-evaluation, hr, recruiting, resume-screening, rubric, shortlist, fair-hiring]
    related_skills: [job-description-writer, interview-question-bank, resume-and-cover-letter, docx-pdf-xlsx-generation]
---

# Resume screening rubric

Use when the user has a role and a pile of resumes (PDF, DOCX, TXT) and wants a fair, consistent first-pass shortlist. You build the rubric, extract evidence and draft scores; a human makes every advance/reject decision. Informational only, not legal or employment advice.

## In Synus cloud (no shell)
Skip Setup (section 2) and the `screen_resumes.py` script; there is no Python or chmod. Instead:
1. `read_file` each uploaded resume (pdf/docx/txt) and the JD. If a file returns no text (scanned PDF), list it as a parse failure; do not guess.
2. Build the rubric exactly as in step 3.1 and show it to the user to calibrate before scoring everyone.
3. Score each candidate yourself against the anchors (1/3/5 per criterion), with a short evidence quote per score, must-have gaps, and the weighted score 0-100. Refer to candidates by ID (C01, C02...) in notes; leave contact details out of evidence quotes.
4. Deliver with `create_file`: `kind: "xlsx"` with the Scores table as a markdown table or CSV text (columns: candidate_id, name, one column per criterion, must_have_gaps, weighted_score, notes), filename `shortlist.xlsx`; optionally a second `kind: "csv"` file for Evidence (candidate_id, criterion, score, evidence, reason); and `kind: "md"` (or `docx` if asked) `summary.md` with top N, borderline cases, must-have failures and parse failures, titled "Draft for human review".
5. Rows are one per candidate; any cell starting with `=`, `+`, `-` or `@` gets a leading apostrophe to block spreadsheet formulas.
On server (VPS) runs with a shell, sections 2-3 below still apply.

## 1. Ask for (once, then proceed)
- The job description (or run `job-description-writer` first). Must-haves vs nice-to-haves.
- Resume files (upload, or a folder the user names). Number of candidates to shortlist.
- Knockout criteria that are lawful and job-related (work authorization if required, location/time zone, license or certification required by law).
- Who reviews the shortlist, and whether candidates were told how their data is processed (privacy notice).
Never log into an ATS or job board unless asked; if asked, use a vault label per SYNUS.md section 5 and the `website-login-with-vault-credentials` skill, and ask before downloading candidate data in bulk.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{resumes,text,work} ~/synus/outputs/<slug>
cp <uploads> $P/resumes/ && chmod 700 $P/resumes && chmod 600 $P/resumes/*   # personal data: keep private
command -v pdftotext || echo "for PDFs: ask before 'sudo -n apt-get install -y poppler-utils' (or convert PDFs to .txt another way and pass the .txt)"
```
DOCX and TXT are read with the Python stdlib. Scanned PDFs need OCR (`tesseract-ocr`, ask before installing); flag them instead of guessing.

## 3. Procedure
1. Build `$P/work/rubric.csv` from the JD, 5-8 criteria, each job-related and observable:
   ```
   criterion,weight,must_have,patterns,anchors
   Python backend,3,yes,python|django|fastapi|flask,"1=mentioned; 3=shipped service; 5=owned production system"
   SQL and data modelling,2,yes,postgres|mysql|sql|schema,"1=used; 3=designed schemas; 5=performance tuning at scale"
   Cloud deployment,1,no,aws|gcp|azure|docker|kubernetes,"1=used; 3=deployed apps; 5=ran infra"
   ```
   `patterns` is a case-insensitive regex used only to find evidence; `anchors` describe what 1/3/5 mean so scoring is consistent. Weights sum to anything; scores are normalized. Do not include proxies for protected traits (school prestige, graduation year, photo, name, address, employment gaps as such).
2. Extract text and gather evidence with the bundled script:
   ```bash
   python3 <skill_dir>/scripts/screen_resumes.py --rubric $P/work/rubric.csv --out $P/work $P/resumes/*
   ```
   It writes `text/` copies (`--text-dir`), `evidence.csv` (candidate, criterion, matched terms, snippet) and `scores_draft.csv` (one row per candidate, per-criterion evidence count, a provisional 0/1/3 per criterion, must-have gaps, weighted score 0-100). It also redacts emails, phones and URLs from snippets and text copies, neutralizes spreadsheet formulas in CSV cells, and writes `parse_failures.csv`. Provisional scores only reflect keyword evidence: read every resume that passes must-haves and adjust scores against the anchors, writing a one-line reason per change.
3. Calibrate: score 2-3 resumes, show the user the reasoning, adjust anchors/weights once, then score the rest the same way. Do not change the rubric midway without re-scoring everyone.
4. Blind where practical: review from `text/` copies with name/contact removed (`--redact-names` replaces the first line, usually the name, with the candidate ID).
5. Write `~/synus/outputs/<slug>/shortlist.xlsx` (sheets: Rubric, Scores, Evidence, Notes) via openpyxl in a project venv (`(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q pandas openpyxl`, then run with `$P/.venv/bin/python`; Ubuntu 24.04 blocks system-wide pip) and `summary.md`: top N with 2-3 evidence bullets each, borderline cases, must-have failures, and resumes that could not be parsed.
6. Hand the shortlist to `interview-question-bank` for probing the weaker criteria per candidate.

## Definition of done
- Every candidate scored on the same rubric version; parse failures listed, none silently dropped.
- Each score above 1 has an evidence snippet or a written reason; must-have gaps are explicit.
- Shortlist and summary in `~/synus/outputs/<slug>/`, marked "draft for human review".
- Rubric saved so later applicants are scored the same way.

## Pitfalls
- Keyword matching rewards keyword stuffing and misses synonyms; it is a pointer to evidence, never the decision.
- PDF layouts (columns, tables) scramble text; spot-check `text/` output against the original.
- Penalizing career gaps, non-traditional paths or non-native phrasing introduces bias; score capability.
- Changing weights after seeing who scores well is post-hoc rationalization; lock the rubric after calibration.

## Safety
- Resumes are personal data: files mode 600, keep them in the project dir, never in public repos, URLs or shared links. Keep only for the retention period the user states; ask before deleting.
- Never auto-reject or contact candidates. Sending rejection or invite emails is sending on the user's behalf: draft and ask first.
- Do not infer or record protected characteristics (age, gender, ethnicity, religion, disability, pregnancy, nationality). Do not search candidates' social media unless the user asks and it is lawful there.
- Automated decision rules (GDPR Art. 22, NYC Local Law 144 bias audits, EU AI Act high-risk rules for hiring) may apply; say so and recommend HR/legal review. Not legal advice.
