---
name: contract-drafting-assistant
description: "Draft agreements (NDA, services, SOW, consulting, residential lease / rental agreement, simple licence) from open templates as a first draft to review with a lawyer; delivered as .docx or .pdf."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [legal, contracts, contract, agreement, nda, lease, rental-agreement, tenancy, templates, docx, pdf, pandoc, drafting]
    related_skills: [privacy-policy-and-terms-generator, document-redline-compare]
---

# Contract drafting assistant

Use when the user wants a first draft of a common agreement: mutual/one-way NDA, freelance or services agreement, statement of work, consulting/contractor agreement, simple licence, residential lease / rental (tenancy) agreement, or a plain-language summary of a contract they received.

**Not legal advice.** Every draft is a starting point for the user and their lawyer. Say so in the summary and put a visible notice at the top of the document. Never tell the user a draft is "enforceable", "safe to sign" or "compliant"; you cannot know that for their jurisdiction.

## 1. Inputs to ask for (one message, then proceed)
- Contract type and purpose (one sentence: who gives what to whom).
- Parties: legal names, entity type, addresses, signatory names/titles. Use placeholders if not given.
- Governing law / jurisdiction (country + state/province). Required; do not guess.
- Commercials: fees, currency, payment terms, deliverables, milestones, term and renewal, termination notice.
- Key positions: IP ownership (assignment vs licence), confidentiality period, liability cap, non-solicit / non-compete (flag that non-competes are restricted or void in many places), warranties, personal data handling.
- Whose side the user is on (sets defaults) and output format (.docx, .pdf, .md).

## 2. Start from a known template, never from nothing
Prefer reputable open templates over free-writing:
- Common Paper standard agreements (CC BY 4.0): mutual NDA, cloud service agreement, professional services, DPA - https://commonpaper.com/standards/
- Bonterms (CC BY 4.0): mutual NDA, cloud terms, professional services - https://bonterms.com
- oneNDA (free, open NDA) - https://www.onenda.org
- Y Combinator SAFE for early financing (always tell the user to involve counsel).

Record the template source, version and licence/attribution requirement in NOTES.md. Download once, respect the site's terms. If no template fits, draft from the clause checklist below and state that the draft is not template-based.

## 3. Procedure
```bash
slug=contract-<party>-<type>; P=~/synus/projects/$slug
mkdir -p "$P" ~/synus/outputs/$slug && cd "$P" && git init -q
command -v pandoc || echo "needs pandoc: sudo apt-get install -y pandoc (ask first; rootless: extract the linux-amd64 tarball from github.com/jgm/pandoc/releases into ~/.local)"
command -v libreoffice || echo "PDF via LibreOffice needs: sudo apt-get install -y libreoffice-writer (ask first)"
```
1. Save the template as `template.md`, converting blanks to `[[DOUBLE_BRACKET]]` placeholders (`[[CLIENT_NAME]]`, `[[EFFECTIVE_DATE]]`, `[[JURISDICTION]]`). Commit it unmodified so every later edit is diffable.
2. Write `terms.json` with the user's answers (only what the contract needs; no ID or bank numbers unless the user insists and the contract requires them).
3. Fill and check placeholders with the bundled script (path relative to this skill's directory):
   ```bash
   python3 <skill_dir>/scripts/fill_template.py template.md terms.json -o draft.md
   # exit 0 = all filled; exit 1 = lists every [[PLACEHOLDER]] still open
   ```
4. Edit clauses to the user's positions. Keep defined terms consistent (capitalised, defined once). Number clauses. Put commercials in a schedule/exhibit rather than scattered through the body.
5. First line of the document: `DRAFT - for discussion only. Not legal advice. Review with a qualified lawyer in <jurisdiction> before signing.`
6. Render:
   ```bash
   pandoc draft.md -o ~/synus/outputs/$slug/draft-v1.docx      # --reference-doc=ref.docx for house styling
   libreoffice --headless --convert-to pdf --outdir ~/synus/outputs/$slug ~/synus/outputs/$slug/draft-v1.docx
   # alternative PDF path: uv tool install weasyprint (needs Pango: libpango-1.0-0 libpangoft2-1.0-0)
   # pandoc draft.md -o ~/synus/outputs/$slug/draft-v1.pdf --pdf-engine=weasyprint
   ```
7. Write `~/synus/outputs/$slug/issues.md`: assumptions made, open points, one-sided or risky clauses, and questions for the lawyer.
8. For each new version: commit, then produce a redline with `document-redline-compare`.

To summarise a contract the user received: extract text (`pdftotext -layout in.pdf -`, or pandoc for .docx), then report parties, term, money, termination, liability cap, IP, auto-renewal, unusual clauses, and deadlines, each with the clause number.

## In Synus cloud (no shell)
Skip every `bash` block (mkdir, git, pandoc, libreoffice, weasyprint, `fill_template.py`, `unzip`, `pdfinfo`, `pdftotext`). Instead:
1. Gather inputs (section 1) in one message. If the user uploaded a contract or template, `read_file` it; a public template page can be read with `fetch_url` (keep its licence/attribution).
2. Fill the template in-model: write the full agreement as Markdown with every `[[PLACEHOLDER]]` replaced by the user's value. Anything still unknown stays as a visible bracketed blank like `[[LANDLORD_ADDRESS]]` and is listed in your reply. Before creating the file, re-scan your text for `[[` and check names, dates, amounts and currency are identical everywhere.
3. Markdown layout that converts cleanly: first line `**DRAFT - for discussion only. Not legal advice. Review with a qualified lawyer in <jurisdiction> before signing.**`; `# <AGREEMENT TITLE>`; a short parties/effective-date paragraph; numbered clauses as `## 1. Definitions`, `## 2. Term` with sub-clauses written as `2.1`, `2.2` at the start of paragraphs (do not rely on auto-numbered lists); commercials in `## Schedule 1 - Fees` (a Markdown table is fine); signature blocks as plain lines (`Signed by: ____________  Name:  Title:  Date:`) for each party.
4. `create_file kind=docx` with that Markdown (editable; the default for drafts). Also `create_file kind=pdf` with the same content if the user wants a print/share copy. Name files like `nda-acme-beta-draft-v1.docx`.
5. Put assumptions, open points, risky clauses and questions for the lawyer in your reply (or `create_file kind=md` named `issues.md` if long). Template source + licence go in the reply too.
6. Contract summary of an upload: `read_file` it, then report the same items as the summary paragraph in section 3, with clause numbers.

**Lease / rental agreement checklist** (residential; commercial leases: outline only, insist on a lawyer): parties (landlord, all tenants, guarantor), premises address and what is included (furniture, parking, storage); term (fixed or periodic), start date, renewal; rent amount, due day, method, late fee (check local caps), rent increases; security deposit amount, where held, return deadline and deductions (many places cap and regulate deposits); utilities and who pays; use and occupancy limits, subletting, pets, smoking; maintenance and repairs split, entry notice for landlord; alterations; termination and notice periods, early-termination; move-in/move-out inspection; required local disclosures (e.g. lead paint, mould, energy rating, deposit scheme); governing law; signatures and date. Tenancy law is heavily local and mandatory terms override the draft; say so.

## Clause checklist (each present or deliberately omitted)
Parties and recitals; definitions; scope/services; fees, invoicing, late payment, taxes; term and termination (cause, convenience, effect); confidentiality; IP ownership and licences; warranties and disclaimers; indemnities; limitation of liability (cap + exclusions); data protection (separate DPA if personal data is processed); non-solicit; independent-contractor status; force majeure; assignment; notices; governing law and venue/dispute resolution; entire agreement, amendment, severability, counterparts, e-signature; signature blocks.

## Quality bar / definition of done
- `fill_template.py` exits 0 (unless the user asked for a blank template).
- Defined terms consistent; cross-references point to real clause numbers; names, dates, amounts and currency match `terms.json`.
- Draft notice present; template source and licence in NOTES.md (CC BY templates need attribution kept).
- .docx is valid (`unzip -tq draft-v1.docx`, package `unzip`) and PDF renders (`pdfinfo draft-v1.pdf`, package `poppler-utils`).
- Summary lists: files, template used, assumptions, top risks, and the recommendation to get a lawyer's review.

## Pitfalls
- Local law (non-competes, consumer protection, worker classification, e-signature validity, stamp duty, mandatory notice periods) overrides template defaults. Flag it, do not resolve it.
- Employment contracts, equity, loans, real estate purchases and commercial leases, immigration, litigation and regulated industries: give an outline at most and insist on a lawyer.
- Mixing two templates creates conflicting definitions; draft from one base.
- Pandoc does not preserve Word auto-numbering from markdown; use a reference .docx if numbering style matters.

## Safety
- Never sign, send for e-signature, email, or upload a contract on the user's behalf without explicit approval for that exact action.
- Never invent statutes, case law, or facts about a counterparty. Cite sources or say you are unsure.
- Keep personal data to what the document needs. Never put vault secrets in documents, `terms.json`, or logs.
- Decline drafts meant to deceive or defraud (hidden terms, backdating, fake agreements, impersonation); offer a legitimate alternative.
