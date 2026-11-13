---
name: business-letter
description: "Write formal and business letters (complaint, recommendation/reference, resignation, request, apology, authorization, application, official notices) in block or modified block format with the right tone; delivered as .docx or .pdf."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [letter, business-letter, formal-letter, complaint, recommendation-letter, reference-letter, resignation, application-letter, request-letter, apology-letter, authorization-letter, official, correspondence, docx, pdf]
    related_skills: [resume-and-cover-letter, email-draft-assistant, contract-drafting-assistant]
---

# Business letter

Use when the user wants a formal letter: complaint, recommendation or reference, resignation, request, apology, authorization, application (job, school, visa, permit), or any official letter to a company, landlord, school, bank or government office. For a job cover letter, prefer `resume-and-cover-letter`. For an email, write the body only (no address blocks) or use `email-draft-assistant`.

## 1. Inputs (infer what you can, ask once for the rest)
Sender name, address, phone/email; recipient name, title, organisation, address; date; purpose in one sentence; key facts (dates, order/account/reference numbers, amounts); what you want the reader to do and by when; enclosures; tone (firm, warm, neutral); format (block default) and country (sets date style and spelling). Anything missing goes in as a visible bracketed placeholder like `[Account number]`, listed in your reply. Never invent facts, reference numbers, quotes or credentials.

## 2. Layout
**Block format (default, most common):** everything left-aligned, no indents, one blank line between parts.
```
Sender Name
Street Address
City, Postcode
email | phone

12 November 2026

Recipient Name, Title
Organisation
Street Address
City, Postcode

Re: Order #48213 - refund for damaged item     (subject line, optional but recommended)

Dear Ms Rivera,

Opening paragraph: who you are (if needed) and why you are writing.

Body: facts in order, one topic per paragraph.

Closing paragraph: the exact action you want, deadline, how to reach you.

Sincerely,

[signature space - 3 blank lines in print]
Sender Name
Title (if writing for an organisation)

Enclosures: receipt, photos
cc: Name
```
**Modified block:** same parts, but the sender address, date, complimentary close and signature start at the centre of the page; paragraphs may also be indented. Use only if asked or the context is traditional (see cloud note below).

**Letterhead:** if writing for a company, put company name/address at the top instead of the sender block, then the date.

**Conventions:**
- Date: US `November 12, 2026`; UK/EU/IN/AU `12 November 2026`. Never numeric only (12/11 is ambiguous).
- Salutation: `Dear Mr/Ms/Dr Surname,` (US business style may use a colon). Unknown name: `Dear Hiring Manager,` / `Dear Customer Relations Team,`. Avoid `To Whom It May Concern` unless truly no recipient exists; never `Dear Sir/Madam` if a team name works.
- Close: `Sincerely,` (named recipient, US) / `Yours sincerely,` (UK, named) / `Yours faithfully,` (UK, unnamed) / `Kind regards,` (less formal) / `Respectfully,` (government, senior officials).
- Length: one page. 3-5 short paragraphs. Sentences under 25 words.

## 3. Tone rules
- Lead with the purpose in the first two sentences. The reader should know what you want before paragraph two.
- Specific beats emotional: dates, numbers, what happened, what was promised.
- Courteous even when firm. No sarcasm, threats you will not carry out, capitals, or exclamation marks.
- Active voice, plain words ("we will refund" not "a refund will be effected"). Cut "I am writing to inform you that"; just inform.
- One clear ask with a reasonable deadline (commonly 10-14 days for complaints).
- Match register to reader: government and legal = formal and neutral; colleague reference = warm but evidence-based.

## 4. Templates (adapt; never paste unchanged)

**Complaint:** 1) What you bought/used, when, reference number. 2) What went wrong, factually, with dates and prior contact (who, when, what was said). 3) Impact (cost, time). 4) Exact remedy wanted (refund of amount X, replacement, repair, written apology) and deadline. 5) Enclosures (receipts, photos, emails). 6) Escalation path stated calmly if relevant ("If I have not heard from you by 26 November, I will refer this to [ombudsman / consumer agency]"). Keep copies; send by a trackable method if money is involved.

**Recommendation / reference:** 1) Your relationship: role, how long, in what capacity you supervised or taught them. 2) Overall endorsement in one sentence, calibrated ("one of the strongest three analysts I have managed in ten years"). 3) Two or three qualities, each with a concrete example and result. 4) Fit for the specific role/programme they are applying to. 5) Offer to be contacted (phone/email). Only claim what the writer actually knows. If the user is the subject drafting for a referee to sign, write it in the referee's voice and say they must edit and approve it.

**Resignation:** 1) Clear statement of resignation from [position], effective [last working day], noting the notice period. 2) Brief, positive thanks (one or two specifics). 3) Offer to help with handover (document tasks, train replacement). 4) Practicalities if needed (return of equipment, final pay, contact for references). No complaints or reasons required; keep it short and gracious. Check the contract notice period.

**Request (information, leave, extension, refund, document, meeting):** 1) The request in one sentence. 2) Reason and context, briefly. 3) Details the reader needs to say yes (dates, amounts, reference numbers, eligibility). 4) Deadline and how to respond. 5) Thanks.

**Apology (from a person or business):** 1) Acknowledge the specific failure without hedging ("We shipped the wrong item on 3 November"). 2) Take responsibility; no "if you were upset" or blaming others. 3) Brief explanation only if it helps (not an excuse). 4) What you have done to fix it now and what changes to prevent repeat. 5) Make amends (refund, credit) and a direct contact. Have a lawyer review apologies that admit liability in legal or insurance disputes.

**Authorization (someone acts on your behalf):** 1) "I, [full name], [ID/account number if required], authorize [full name of agent, relationship] to [specific act: collect documents / discuss my account / pick up my child] on my behalf." 2) Scope and limits (exactly what is and is not allowed). 3) Validity dates. 4) Instruction that the agent will carry their own ID. 5) Your contact details for verification. 6) Signature, printed name, date; witness or notarisation line if the institution requires it. Include only the ID numbers the recipient asked for.

**Application (job, admission, permit, visa support, grant):** 1) What you are applying for and reference/posting number. 2) Your two or three strongest qualifications tied to their criteria. 3) Why this organisation/programme. 4) Enclosures and availability. Job applications: defer to `resume-and-cover-letter` for structure.

**Other official letters** (notice to landlord, address change, formal notice, letter to a government office): state who you are with any reference number, the fact or request, the legal/contractual basis if known ("under clause 9 of our lease"), deadline, enclosures. Do not cite laws you have not verified; use `web_search` + `fetch_url` on official sites if a rule matters, and cite it.

## 5. In Synus cloud (no shell)
No shell, pandoc or LibreOffice: write the letter yourself and produce the file with `create_file`.
1. If the user uploaded context (invoice, email thread, CV, contract), `read_file` it first and pull exact facts from it.
2. Write the full letter as Markdown in block format. The converter joins consecutive lines into one paragraph (trailing spaces do not break lines), so put a blank line after EVERY address, date, close and signature line, or the address collapses into one run-on line. Bold the subject line (`**Re: ...**`). No `#` headings unless on letterhead (`# Company Name` at the top is fine). Put `[Signature]` on its own paragraph before the typed name.
3. `create_file kind=docx` (editable, default) with a filename like `complaint-letter-acme-2026-11-12.docx`. Also `create_file kind=pdf` with the same Markdown when the user wants to print, sign or send as-is. Use `kind=md` or `txt` only if asked.
4. Modified block cannot be laid out precisely from Markdown: use block format and say so, unless the user insists, in which case make `kind=html` with a two-column CSS layout (then they can print to PDF).
5. In the reply: one-line summary of the letter, the placeholders to fill, and send tips (keep copies, trackable delivery for complaints/legal notices, sign before scanning). Do not send, email or post the letter for the user without their explicit approval.

## 6. On servers (shell available)
Write `letter.md`, then `pandoc letter.md -o letter.docx` and convert to PDF with `libreoffice --headless --convert-to pdf letter.docx` (ask before installing either). For modified block, generate HTML with CSS and print with `weasyprint`.

## 7. Quality check before delivering
- Purpose clear in the first two sentences; one explicit ask with a deadline (where relevant).
- Names, titles, dates, amounts and reference numbers identical everywhere and consistent with the source documents.
- Salutation matches close (named vs unnamed) and the country style.
- Fits on one page; no typos; no unfilled placeholders except those you listed.
- No invented facts, no defamatory statements about named people, no threats; formal notices carry the "not legal advice" caveat when legal rights are involved.
