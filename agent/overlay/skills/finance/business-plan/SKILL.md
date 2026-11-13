---
name: business-plan
description: "Write an investor- or bank-ready business plan for a startup or small business: executive summary, problem/solution, sourced market sizing (TAM/SAM/SOM), competition, business model, go-to-market, operations, financial projections table (also as xlsx), risks and the ask. Delivered as docx/pdf plus an xlsx of the projections."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [business-plan, startup, plan, investor, financial-projections, market-sizing, tam-sam-som, fundraising, strategy]
    related_skills: [financial-model-spreadsheet, slide-deck-builder, competitor-research, market-data-research, docx-pdf-xlsx-generation]
---

# Business plan

Use when the user wants a business plan, startup plan, investor memo, bank/loan plan or "plan for my business idea". The output is a clear document a busy investor or loan officer can read in 10 minutes, plus the projections as a spreadsheet. Projections are illustrative assumptions, not financial advice; say so in the document.

## In Synus cloud (no shell)
- Skip python-docx, openpyxl, pandoc, pip and every shell step. Use only these tools:
  - `read_file` for anything uploaded (notes, pitch deck pdf/pptx text, csv/xlsx of past sales, docx drafts); `view_image` for uploaded screenshots/logos (describe, cannot embed).
  - `web_search` + `fetch_url` for market size, competitor and pricing facts. Fetch the page you cite; do not cite a search snippet alone.
- Deliverable 1, the plan: `create_file` with `kind: "docx"` (default, editable) or `kind: "pdf"` (if the user wants a fixed file to send), `filename: "<company>-business-plan.docx"`, `content:` the whole plan as Markdown: `#` title, `##` sections, `###` subsections, `-` bullets, `**bold**`, pipe tables. No images, charts, colors, HTML or footnote syntax; put sources as a numbered list at the end and cite inline as `[1]`.
- Deliverable 2, the projections: `create_file` with `kind: "xlsx"`, `filename: "<company>-projections.xlsx"`, `content:` a Markdown table or CSV (one sheet, first row = bold header). Cells are VALUES, not formulas (a leading `=` is neutralised), so compute every number yourself and double-check sums. Write numbers plain: `125000`, `0.35`, `-42000` (no `$`, commas, `%` or `k`), otherwise they land as text. Put the currency and units in the header (`Revenue (USD)`). Add assumption rows below a blank row.
- If the user also wants a pitch deck, `load_skill` `slide-deck-builder` and build it from this plan. If they want a live formula-driven model, explain that cloud xlsx is values-only and offer a server run with the `financial-model-spreadsheet` skill.
- After creating, reply with a 4-6 line summary (the one-line pitch, SOM, year-3 revenue, break-even month, the ask) and the list of assumptions the user must confirm. Do not paste the whole plan into chat.

On server (VPS) runs with a shell you may build a formula-driven workbook with openpyxl (see `financial-model-spreadsheet`) and render the plan with python-docx or pandoc; the content and structure below are the same.

## Step 1. Gather inputs (infer, ask only what blocks you)
Business and one-line description, stage (idea / MVP / revenue), location and currency, customer and their pain, price points, any real traction (users, revenue, pilots, LOIs), team, costs you know (rent, salaries, COGS), the purpose (equity raise, bank loan, grant, own planning) and the amount sought. If details are missing, choose reasonable assumptions, label them `Assumption:` and list them at the end. Never invent traction, customers, quotes, partnerships or team credentials; use bracketed placeholders like `[pilot customer name]`.

## Step 2. Research (before writing)
Run 4-8 targeted searches, e.g. `"<industry> market size 2025 report"`, `"<segment> number of businesses <country> statistics"`, `"<competitor> pricing"`, `"<industry> average gross margin"`, `"<industry> customer acquisition cost benchmark"`. Prefer government statistics, industry associations, public company filings and named research firms; note the year and the source's own definition of the market. Record each fact as: figure, year, source title, URL. If sources disagree, show the range and pick the conservative one.

## Step 3. Market sizing (show the math)
- **TAM**: whole market spend for the problem, from a cited report OR built up.
- **SAM**: the part you can actually serve (geography, segment, channel).
- **SOM**: realistic 3-5 year capture, justified by your sales capacity, not "1% of a huge market".
- Prefer bottom-up: `# target customers x annual price = SAM`, then SOM from your GTM funnel. Give top-down as a cross-check. Present as a table (example figures are illustrative only):

| Level | Definition | Calculation | Value (USD) | Source |
|---|---|---|---|---|
| TAM | US small restaurants' POS software spend | 660,000 restaurants x 1,200/yr | 792M | [1] |
| SAM | Independent restaurants in 10 metro areas | 95,000 x 1,200 | 114M | [1][2] |
| SOM | Year-5 share reachable with 6 reps | 3,800 customers x 1,200 | 4.6M | Assumption |

## Step 4. Write the plan (this section order)
1. **Cover**: company, one-line pitch, date, contact, "Confidential".
2. **Executive summary** (max 1 page, write last): problem, solution, market (SOM), traction, model, team, financial headline (year-3 revenue, break-even), the ask and use of funds. Someone who reads only this must get the whole story.
3. **Problem**: who has it, how it hurts (time, money, risk) with one cited stat, how they cope today.
4. **Solution**: what it is, how it works in 3 steps, why it is 10x better on one dimension. Product status and roadmap (now / 6 months / 12 months).
5. **Market**: the TAM/SAM/SOM table, growth rate and drivers (why now).
6. **Competition**: table of 4-6 real competitors and alternatives (incl. "do nothing"/spreadsheets) with columns Price, Target customer, Strength, Weakness; then 2-3 lines on your defensible advantage (data, distribution, cost, regulation, network effects). Never claim "no competitors".
7. **Business model**: how you charge, price tiers, unit economics table (price, COGS, gross margin, CAC, payback months, LTV, LTV/CAC). Benchmark against cited industry numbers.
8. **Go-to-market**: beachhead segment, channels ranked by expected CAC, the funnel with conversion assumptions, launch milestones by quarter, partnerships.
9. **Operations**: location, suppliers/tech stack, key processes, headcount plan by year, legal/regulatory needs (licences, data privacy).
10. **Team**: founders and key hires with relevant proof; gaps you will hire for; advisors (real only).
11. **Financial projections**: the table below, key assumptions, break-even month, cash runway, and a one-line base/downside sensitivity.
12. **Risks and mitigations**: 5-7 rows, table Risk / Likelihood / Impact / Mitigation (market, execution, competition, regulatory, funding, key person).
13. **The ask**: amount, instrument (equity/SAFE/loan/grant), what it buys (milestones it reaches), use of funds table (% by category summing to 100), runway in months. For a bank loan: repayment schedule and collateral instead.
14. **Appendix**: assumptions list, sources (numbered, with URL and year).

## Financial projections table (in the doc AND the xlsx)
Yearly for 3 years (5 if asked); example below is illustrative and internally consistent (starting cash 0, 500000 raised in year 1); add monthly year-1 only if the user wants it. Rows, in this order:

| Line item (USD) | Year 1 | Year 2 | Year 3 |
|---|---|---|---|
| Customers (end of year) | 120 | 480 | 1300 |
| Revenue | 86400 | 432000 | 1326000 |
| Cost of goods sold | 21600 | 99400 | 278500 |
| Gross profit | 64800 | 332600 | 1047500 |
| Gross margin | 0.75 | 0.77 | 0.79 |
| Sales and marketing | 90000 | 210000 | 380000 |
| Salaries (non-S&M) | 140000 | 260000 | 420000 |
| General and admin | 30000 | 45000 | 70000 |
| EBITDA | -195200 | -182400 | 177500 |
| Funding received | 500000 | 0 | 0 |
| Cash at year end | 304800 | 122400 | 299900 |

Rules: revenue = customers x price (show the driver), gross profit = revenue - COGS, EBITDA = gross profit - opex, cash = prior cash + EBITDA + funding (state the funding inflow as its own row if used). Recheck every subtraction before writing. Growth must match the GTM capacity (reps, ad budget x conversion); flag anything above roughly 3x year-over-year after year 2. In the doc, format money readably ($86.4K); in the xlsx keep plain numbers.

## Writing rules
- Plain, confident, specific. Short paragraphs, one idea each; tables for anything numeric.
- Every market or benchmark number has a citation; every internal number is either real data or a labelled assumption.
- No hype words ("revolutionary", "disruptive", "massive"). Show, with numbers.
- Match the audience: VCs want market size, growth and the ask up front; banks want cash flow, collateral and repayment; grant bodies want impact and budget.
- Length: 8-15 pages; executive summary never over one page.

## Quality checklist (before create_file)
- Exec summary numbers equal the body and the table; use-of-funds sums to 100%.
- SOM is less than SAM is less than TAM, with the calculation shown.
- Competitors are real and fetched; pricing has a source or is marked "est.".
- xlsx rows parse as numbers (no symbols); the doc says "Projections are illustrative estimates based on the assumptions listed, not financial advice."
