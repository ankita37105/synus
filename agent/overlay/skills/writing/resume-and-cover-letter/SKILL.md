---
name: resume-and-cover-letter
description: "Write your own resume/CV and cover letter: create, rewrite or tailor a truthful, ATS-friendly resume to a job posting and export it as DOCX/PDF. Use when the user is applying for a job (resume writer, CV writer, job application)."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [resume-writer, resume-builder, make-resume, resume, cv, job-application, cover-letter, cv-writer, cv-builder, job-search, ats, pdf, docx, career]
    related_skills: [long-form-article-writer, docx-pdf-xlsx-generation, translation-and-localization]
---

# Resume and cover letter

Use when the user wants a new resume/CV, a resume tailored to a specific job, a cover letter, or a review of what they have. Everything must be true; you improve wording and focus, never facts.

## In Synus cloud (no shell)
Skip every `bash` block (mkdir, git, pandoc, pdftotext, trafilatura, weasyprint, hunspell). Instead:
1. Read inputs: `read_file` on the uploaded resume (pdf/docx/txt); `fetch_url` on the job posting URL (or use the pasted text). Do steps 3-5 in your head/reply, not in files.
2. Write the resume as clean Markdown with this ATS-friendly structure (single column, no tables, no images, no columns, no emoji/icons):
   ```markdown
   # Firstname Lastname
   City, Country | email@example.com | +1 555 000 0000 | linkedin.com/in/handle

   ## Summary
   Two or three lines aimed at the target role.

   ## Experience
   ### Job Title, Employer (City)
   *Mmm YYYY - Present*
   - Action verb + what + measurable result.

   ## Skills
   Languages: ... | Tools: ... | Certifications: ...

   ## Education
   ### Degree, Institution
   *YYYY*
   ```
3. Call `create_file` with `kind: "docx"` and that Markdown, filename `Firstname-Lastname-Resume.docx` (editable copy for the user). Call it again with `kind: "pdf"` and the same Markdown, filename `Firstname-Lastname-Resume.pdf` (the copy to submit). Default to both unless the user asked for one.
4. Cover letter: same two calls with its Markdown (name/contact line, date, greeting, 3-4 paragraphs, sign-off), filenames `...-Cover-Letter.docx` / `.pdf`. No headings inside the letter body.
5. Instead of `pdftotext`/`hunspell`, proofread the Markdown yourself before calling `create_file`: tense, date format, typos, one page (about 450-600 words) or two pages max.
6. Reply with: what you changed, keyword coverage vs the posting, and gaps the user must fill or confirm (bracket any unconfirmed number as `[X%]` rather than inventing it).
On server (VPS) runs with a shell, the steps below still apply.

## 1. Inputs to ask for
- Current resume (any format) or, if none, work history: titles, employers, dates, what they did, results with numbers.
- The target job posting (text or URL) or target role and seniority; country (US resume vs UK/EU CV conventions, photo/no photo, length).
- Must-include or must-hide items (employment gaps they want framed, current employer confidentiality).
- Output format (PDF, DOCX, both) and language.
Keep personal data to what the document needs. Never ask for ID numbers, date of birth or marital status unless the user's country's norms require it and they choose to include it.

## 2. Set up and extract
```bash
SLUG=resume-<target>; P=~/synus/projects/$SLUG; mkdir -p $P ~/synus/outputs/$SLUG; cd $P && git init -q
pandoc old-resume.docx -t plain -o old.txt                   # DOCX -> text (apt install pandoc)
pdftotext -layout old-resume.pdf old.txt                     # PDF -> text (apt install poppler-utils)
uv tool install trafilatura                                 # once, if missing
trafilatura -u "<job-url>" > job.txt                         # posting; or paste into job.txt
```
Do not scrape job boards in bulk or behind logins; fetch the one posting the user gave.

## 3. Analyze the posting
Write `match.md`: the 8-15 key requirements and keywords from `job.txt` (skills, tools, certifications, responsibilities), each mapped to evidence from the user's history, or marked as a gap. Gaps are told to the user, never invented.

## 4. Write the resume (`resume.md`)
- Order: name and contact (city, email, phone, LinkedIn/portfolio), 2-3 line summary aimed at the target role, experience (reverse chronological), skills, education, optional projects/certifications.
- Bullets: action verb + what + measurable result ("Cut deploy time from 40 to 8 minutes by moving CI to cached builds"). 3-6 bullets per recent role, fewer for older roles. Use numbers only if the user supplied or confirmed them.
- Mirror the posting's exact keywords where they are true (ATS matching), but keep it readable.
- Length: 1 page under ~10 years experience, 2 pages max otherwise (academic CVs excepted).
- ATS-safe layout: single column, standard headings (Experience, Education, Skills), no tables or text boxes for core content, no text in images, standard fonts, dates as `MMM YYYY`.

## 5. Write the cover letter (`cover-letter.md`)
- 250-400 words, addressed to a named person if known, otherwise the team.
- Para 1: the role and one specific reason this company. Para 2-3: two or three achievements that map to their top requirements, with evidence. Final: availability and a plain call to action.
- No cliches ("I am writing to express my interest"), no restating the whole resume, no flattery the user cannot back up. Match the user's voice.

## 6. Export
```bash
# DOCX with a clean style: create once, edit fonts/margins in reference.docx, reuse
pandoc -o reference.docx --print-default-data-file reference.docx
pandoc resume.md --reference-doc=reference.docx -o ~/synus/outputs/$SLUG/Firstname-Lastname-Resume.docx
# PDF via HTML + WeasyPrint (no LaTeX needed)
sudo apt install -y libpango-1.0-0 libpangoft2-1.0-0         # WeasyPrint system libs (Ubuntu 24.04)
uv tool install weasyprint
pandoc resume.md -s --css resume.css -o resume.html --metadata title=" " && weasyprint resume.html ~/synus/outputs/$SLUG/Firstname-Lastname-Resume.pdf
pdftotext ~/synus/outputs/$SLUG/Firstname-Lastname-Resume.pdf - | head -40    # ATS check: text extracts in order
```
Keep `resume.css` minimal: 10.5-11pt body, 0.6-0.8in margins, no colors that hurt printing. Repeat for the cover letter.

## Quality bar (definition of done)
- Every claim traceable to what the user told you; numbers confirmed by the user.
- Key posting requirements covered where true; gaps listed for the user in the summary.
- PDF text extracts cleanly in reading order; page count within target; no typos (`hunspell -l -d en_US resume.md`).
- Consistent tense (past for previous roles, present for current), date format and punctuation.
- Files named `Firstname-Lastname-Resume.pdf` / `...-Cover-Letter.pdf` in `~/synus/outputs/<slug>/`, plus a short summary of changes and gaps.

## Pitfalls
- Inventing titles, degrees, employers, dates, metrics or skills. This can cost the user the job or worse.
- Keyword stuffing or hidden white text: ATS and recruiters penalize it.
- One generic resume for every posting; tailor the summary and top bullets per job.
- Fancy two-column templates that ATS parsers scramble.

## Safety and privacy
- Truthfulness is non-negotiable: decline to fabricate credentials or references and say why.
- Resumes hold personal data: keep files inside the project and outputs dirs, do not upload them to third-party services, and do not include them in logs or memory beyond what is needed.
- Do not submit applications, email recruiters or post on job sites on the user's behalf without explicit approval for each one. If a job-site login is needed, use the vault entry by label only and never print it.
- Salary negotiation, visa and employment-law questions: general information only, not legal or financial advice; suggest a professional for decisions.
