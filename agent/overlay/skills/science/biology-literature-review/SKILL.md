---
name: biology-literature-review
description: "Run a systematic-style biomedical literature review using PubMed (NCBI E-utilities), Europe PMC and bioRxiv APIs, with screening and an evidence table."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [biology, literature-review, pubmed, biorxiv, europepmc, evidence]
    related_skills: [source-verification, web-research-report, bioinformatics-basics, arxiv]
---

# Biology literature review

Informational research, not medical advice. State evidence quality and gaps.

## 1. Question and criteria
Frame with PICO (Population, Intervention, Comparator, Outcome) or a topic statement. Write inclusion/exclusion criteria (years, species, study types, languages) in `protocol.md` before searching. Keep the exact queries and dates.

## 2. Search (free APIs, no key needed; be polite: max 3 requests/s without an NCBI key; add `&tool=synus&email=<user email if known>`)
PubMed:
```bash
curl -s "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/esearch.fcgi?db=pubmed&retmode=json&retmax=200&term=%28CRISPR%5BTitle%2FAbstract%5D%29+AND+%28sickle+cell%5BMeSH%5D%29+AND+2019%3A2026%5Bdp%5D" | jq '.esearchresult | {count, idlist}'
curl -s "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/esummary.fcgi?db=pubmed&retmode=json&id=ID1,ID2" | jq '.result'
curl -s "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/efetch.fcgi?db=pubmed&rettype=abstract&retmode=text&id=ID1"
```
Use MeSH terms plus free-text synonyms joined with OR inside concepts and AND between concepts.
Europe PMC (includes preprints and full-text open access):
```bash
curl -s "https://www.ebi.ac.uk/europepmc/webservices/rest/search?query=%22gene+drive%22+AND+PUB_YEAR:[2020+TO+2026]&format=json&pageSize=100&resultType=lite" | jq '.resultList.result[] | {id, source, title, pubYear, doi}'
```
bioRxiv/medRxiv (date-range browse, no keyword search; filter locally):
```bash
curl -s "https://api.biorxiv.org/details/biorxiv/2026-01-01/2026-03-31/0" | jq '.collection[] | select(.title|test("microbiome";"i")) | {doi,title,date,category}'
```
If an MCP server for bioRxiv/PubMed is enabled, prefer it. Preprints are NOT peer reviewed: label them. Check if a preprint was later published (`https://api.biorxiv.org/pubs/biorxiv/<doi>`).

## 3. Screen
Deduplicate by DOI/PMID. Screen titles/abstracts against criteria (note reason for exclusion), then read full text of the includes (open-access via Europe PMC, PMC, publisher). Keep counts for a PRISMA-style flow: identified, deduplicated, screened, included.

## 4. Extract and appraise
Evidence table `evidence.csv`: citation (first author, year, journal), PMID/DOI, design (RCT, cohort, in vitro, animal, review), species/sample size, intervention/exposure, main result with effect size, limitations, funding/conflicts. Appraise risk of bias roughly (randomization, blinding, sample size, controls, replication). Prefer systematic reviews/meta-analyses and replicated findings.

## 5. Synthesize
Group by theme, state consensus vs conflict, evidence strength (strong/moderate/weak/insufficient), mechanistic vs clinical evidence, and research gaps. Quote numbers exactly. Never cite a paper you did not open at least at abstract level; never invent PMIDs or DOIs, and verify each identifier resolves.

## Deliver
`~/synus/outputs/<slug>/review.md` with: question, methods (queries, dates, databases), flow counts, synthesis, evidence table, references list with PMID/DOI links, limitations. Final message: bottom line, confidence, key gaps.
