---
name: dataset-prep-and-cleaning
description: "Profile, clean, deduplicate, label-check and split a dataset (CSV/JSONL/Parquet/text) for ML training, fine-tuning or evaluation."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [ai, ml, data, dataset, cleaning, pandas, polars, deduplication, pii, fine-tuning, jsonl]
    related_skills: [model-evaluation-harness, rag-pipeline-build, data-analysis-python, charts-and-visualization]
---

# Dataset prep and cleaning

Use when the user has raw data (exports, scraped text, logs, labeled spreadsheets, chat transcripts) and needs a clean, documented dataset for training a classifier, fine-tuning an LLM, building an eval set, or analysis.

## 1. Ask for (once)
- Files and where they came from (source, license, whether they contain personal data).
- Target use: tabular model, text classification, instruction/chat fine-tune (JSONL), embeddings/RAG, eval set.
- Target column / label set and its meaning; required output format (CSV, Parquet, JSONL with `{"messages":[...]}` or `{"prompt","completion"}`).
- Split policy: random, by time, or grouped (by user/document) to avoid leakage. Default 80/10/10, fixed seed 42.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work,data} ~/synus/outputs/<slug>
cp <uploads> $P/raw/ && chmod -R go-rwx $P/raw && sha256sum $P/raw/* > $P/raw/SHA256SUMS
cd $P && uv init --no-readme -q && uv add pandas pyarrow polars scikit-learn datasketch langdetect
# optional: uv add ftfy (fix mojibake), uv add presidio-analyzer (PII detection, needs a spaCy model)
```
Never modify files in `raw/`; every transformation is a script in `work/` that reads raw and writes `data/`.

## 3. Procedure
1. **Inspect**: `file -i raw/*`, `head -c 2000`, `wc -l`. Load with explicit dtypes/encoding; print shape, dtypes, 5 sample rows, and column mapping.
2. **Profile** (write `work/profile.md`): per column null %, unique count, top values, min/max, string length distribution; label distribution; duplicate count. `uv run python <skill_dir>/scripts/profile_dataset.py raw/data.csv --out work/profile.md` gives a quick stdlib-only report for CSV/JSONL.
3. **Fix types and text**: parse dates to ISO 8601 UTC, numbers with locale care (`1.234,56`), strip whitespace and control chars, normalize Unicode (`unicodedata.normalize("NFC")`, `ftfy.fix_text`), unify category spellings via an explicit mapping file `work/value_map.csv`.
4. **Missing values**: decide per column (drop row, impute median/mode, explicit `unknown`), and record the decision. Never impute the label.
5. **Deduplicate**: exact (hash of normalized text/key columns), then near-duplicates for text with MinHash LSH (`datasketch`, Jaccard ~0.8 on 5-gram shingles). Keep the first, log the rest to `work/removed_duplicates.csv`.
6. **Filter**: wrong language (`langdetect`), empty/too short/too long items, boilerplate, obviously broken rows. Log counts removed per rule.
7. **Labels**: check label set against the spec, find conflicting labels for identical inputs, and sample 30-50 items per class for a manual spot-check; report suspected label noise rather than silently relabeling.
8. **PII**: scan for emails, phones, card numbers, IDs (regex + optional presidio). Mask or drop per the user's instruction; default mask (`<EMAIL>`, `<PHONE>`). Report counts, never the values.
9. **Split**: `sklearn.model_selection.train_test_split` with `stratify=` for class balance, `GroupShuffleSplit` for grouped data, or a date cutoff for time series. Dedup across splits (no test item near-duplicates a train item).
10. **Export**: `data/train|val|test.{parquet,jsonl}`; for chat fine-tunes validate every line parses and has the right roles. Write `data/DATASET_CARD.md`: sources, license, row counts before/after each step, schema, label distribution per split, known issues, PII handling, seed, script versions. Copy deliverables to `~/synus/outputs/<slug>/`.
11. Commit the scripts (not the data) to git so the pipeline reruns from `raw/` with one command (`uv run python work/build.py`).

## Definition of done
- Pipeline reruns from `raw/` deterministically (same seed -> same file hashes).
- Row counts reconcile: raw = kept + removed per rule, all logged.
- No exact or near duplicates across splits; label distribution per split reported; schema validated.
- Dataset card written; PII handling stated; profile before/after included.

## Pitfalls
- Leakage: the same user/document/time period in train and test, or features derived from the label.
- Excel mangling: leading zeros, IDs as floats, dates auto-converted. Read IDs as strings.
- Silent encoding errors (`errors="ignore"` hides data loss); prefer failing loudly and fixing.
- Over-cleaning text (lowercasing, stripping punctuation) for LLM fine-tunes hurts; keep natural text.
- Class imbalance: report it; do not oversample the test set.

## Safety
- Data may contain personal data: keep it private (mode 700), never commit or upload it, collect nothing beyond the task, and ask before sharing outputs externally.
- Check the source license / terms; do not build datasets from scraped content the user has no right to use, and flag copyrighted or personal data for the user's decision.
- Ask before deleting any original file. Never print vault secrets; if data must be downloaded from a site, use a vault label per SYNUS.md section 5 and ask first.
- Datasets about people (hiring, credit, health) can encode bias: report group distributions and flag legal/ethical risk; this is not legal advice.
