---
name: job-description-writer
description: "Write a clear, inclusive, accurate job description and posting from a role brief, with a bias/clarity lint pass. Use when hiring."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [hr, recruiting, hiring, job-description, job-posting, inclusive-language]
    related_skills: [resume-screening-rubric, interview-question-bank, onboarding-checklist, docx-pdf-xlsx-generation, landing-page-copy]
---

# Job description writer

Use when the user needs a job description (JD), a public job posting, or a rewrite of an existing one. The JD is also the source of truth for the screening rubric and interview plan, so write each requirement so it can be checked. Informational only, not legal or employment advice.

## 1. Ask for (once, then draft with sensible defaults)
- Job title, team, reporting line, level/seniority, employment type (full-time, part-time, contract), start date.
- Location and work model (on-site, hybrid with number of days, remote with allowed countries/time zones).
- The 3-6 outcomes this person must deliver in the first 6-12 months (better than a task list).
- Must-have vs nice-to-have skills. Push back on inflated must-haves (years of experience, degrees) that are not truly required.
- Pay range and currency, benefits, visa sponsorship (y/n). Many jurisdictions require a pay range in postings (several US states and cities; the EU Pay Transparency Directive applies from June 2026); flag it if missing.
- Company blurb, values, hiring steps and timeline, how to apply, accommodation contact.
- Existing JDs or a reference posting to match tone (file or paste).

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{drafts,work} ~/synus/outputs/<slug>
command -v pandoc || echo "pandoc missing: ask before 'sudo -n apt-get install -y pandoc'"
```

## 3. Procedure
1. Write `$P/work/role-brief.md` from the answers: outcomes, must-haves, nice-to-haves, constraints. Every must-have must be observable in a resume, work sample or interview.
2. Draft `$P/drafts/jd.md` in this order:
   - Title (plain and searchable: "Senior Backend Engineer", not "Code Ninja"), location/work model, type, pay range.
   - About the role (2-3 sentences: why it exists, its impact).
   - What you will do (5-8 outcome-oriented bullets starting with verbs).
   - What you bring: must-haves (max 6-8) and nice-to-haves (labeled "not required").
   - What we offer (pay, benefits, learning, flexibility; concrete, no fluff).
   - Hiring process (steps, rough duration), how to apply, accommodation line, equal-opportunity statement.
3. Lint for bias and clarity with the bundled script (stdlib only):
   ```bash
   python3 <skill_dir>/scripts/jd_lint.py $P/drafts/jd.md
   python3 <skill_dir>/scripts/jd_lint.py $P/drafts/jd.md --json > $P/work/lint.json
   ```
   It flags gender-coded words, age-coded and ableist phrasing, hype/jargon, years-of-experience demands, degree requirements without "or equivalent", long lists, and missing pay range, work model, EEO line, accommodation contact or how-to-apply. Fix or justify each flag; it is a heuristic, not a verdict.
4. Produce variants as needed: job-board posting (~300-600 words), long internal JD, a short social blurb (~60 words). Keep facts identical across them.
5. Export: `pandoc $P/drafts/jd.md -o ~/synus/outputs/<slug>/jd.docx` (PDF via `docx-pdf-xlsx-generation` if wanted), and copy `jd.md` there too.
6. If the user is running the full process, pass the must-have list to `resume-screening-rubric` and the outcomes to `interview-question-bank`.

## Definition of done
- Every must-have is genuinely required and observable, and will appear in the rubric; nice-to-haves are labeled.
- Pay range, location/work model, employment type, process and how-to-apply are present (or the user chose to omit them; noted).
- `jd_lint.py` shows no unexplained flags.
- Files in `~/synus/outputs/<slug>/` (md + docx); summary lists open questions for the user.

## Pitfalls
- Long must-have lists deter qualified applicants, especially those who apply only when they meet every point. Keep must-haves short.
- "X+ years" is a weak proxy; describe the capability. Degrees are often not needed; say "or equivalent experience".
- Age-coded wording ("digital native", "recent graduate", "young team") and non-essential physical requirements can be discriminatory.
- Do not copy another company's posting verbatim; write original text.
- Vague pay ("competitive") lowers trust and may break pay-transparency rules.

## Safety
- Not legal advice: employment law differs by country and state (pay transparency, protected characteristics, right-to-work wording). Recommend HR/legal review before publishing.
- Never state or imply a preference for any protected characteristic (age, sex, race, religion, disability, nationality, etc.).
- Publishing to a job board or the company site is a public action: prepare it and ask first. Paid or promoted postings cost money: ask first. If a board login is needed, use a vault label per SYNUS.md section 5 and the `website-login-with-vault-credentials` skill; never print the secret.
