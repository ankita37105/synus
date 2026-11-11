---
name: model-evaluation-harness
description: "Build a repeatable eval for an LLM, RAG system or ML model: test set, metrics, baseline comparison and a scored report."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [ai, ml, evaluation, llm-eval, metrics, benchmark, regression-testing, scikit-learn, rag]
    related_skills: [local-llm-serving-ollama, rag-pipeline-build, dataset-prep-and-cleaning, testing, charts-and-visualization]
---

# Model evaluation harness

Use when the user needs to know whether a model, prompt, RAG pipeline or classifier is good enough, which of several options is best, or whether a change made things worse. Produces numbers on a fixed test set, not impressions.

## 1. Ask for (once)
- System under test: endpoint (Ollama, an OpenAI-compatible API by vault label, local script) or model file; what "good" means for the user's task.
- Test data: existing labeled examples, or permission to draft 30-100 cases from their docs/logs for them to review. Never evaluate on training data.
- Candidates to compare (models, prompts, settings) and a budget limit if any paid API is involved.
- Pass threshold or decision rule (e.g. "ship if accuracy >= 90% and no safety failures").

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/eval/{cases,runs} ~/synus/outputs/<slug>
cd $P && uv init --no-readme -q && uv add pandas scikit-learn matplotlib
# optional: uv add rapidfuzz (fuzzy match), sentence-transformers (semantic similarity), ragas (RAG metrics, needs a judge model)
```

## 3. Test set format
`eval/cases/<suite>.jsonl`, one case per line:
```json
{"id": "refund-001", "input": "Can I get a refund after 40 days?", "expected": "no", "check": "contains", "tags": ["policy"], "expected_sources": ["refund-policy.pdf"]}
```
`check` is one of `exact`, `contains`, `regex`, `json_field:<key>`, `not_contains`, `judge`. Cover: common cases (~60%), edge cases, adversarial/prompt-injection, "should refuse / not in documents", and formats the downstream code parses. Version the file in git; never edit cases to make a run pass.

## 4. Procedure
1. **Baseline** first: current production setup or the simplest option.
2. **Run** each candidate with fixed settings (temperature 0 or fixed seed, same prompt template, same `num_ctx`). For LLM endpoints use the bundled runner:
   ```bash
   python3 <skill_dir>/scripts/run_eval.py eval/cases/main.jsonl \
     --base-url http://127.0.0.1:11434/v1 --model qwen2.5:7b \
     --system-file eval/system.txt --out eval/runs/qwen7b-$(date +%Y%m%d-%H%M).jsonl
   ```
   For a paid API, pass the key through the environment (`--api-key-env OPENAI_API_KEY`, set via `synus-secrets run <label> -- ...` or the exported vault env var), never on the command line. The runner prints pass rate, per-tag rates, latency p50/p95 and writes per-case results.
3. **Deterministic metrics** where possible:
   - Classification: accuracy, macro F1, per-class precision/recall, confusion matrix (`sklearn.metrics.classification_report`).
   - Regression: MAE, RMSE, R^2; compare to a naive baseline (mean / last value).
   - Extraction/JSON: parse rate, per-field exact match.
   - RAG: retrieval hit rate@k (expected source in top-k), answer correctness, citation validity, refusal rate on unanswerable questions.
4. **LLM-as-judge** only for open-ended answers: a fixed rubric (1-5 or pass/fail with criteria), judge model different from or stronger than the candidate, temperature 0. Calibrate by hand-grading 20 cases and reporting agreement; judges favor long answers and their own family.
5. **Statistics**: with n cases, report pass rate with a 95% interval (Wilson). Differences under ~5 points on < 200 cases are usually noise; rerun stochastic setups 3x and report mean and spread.
6. **Error analysis**: read every failure for the top 2 candidates, group into causes (retrieval miss, format, hallucination, refusal, wrong label), and list the top 3 fixes.
7. **Report** `~/synus/outputs/<slug>/eval-<date>.md`: setup (model tags, prompt hash, data version, settings), table of metrics per candidate, intervals, latency and cost per 1k cases, failure categories with 2-3 examples each, recommendation against the user's decision rule. Chart with `charts-and-visualization` if more than 3 candidates.
8. **Regression gate** (if asked): a script or scheduled job that reruns the suite after prompt/model changes and flags drops beyond the threshold; job prompt self-contained.

## Definition of done
- Test set versioned, reviewed by the user or clearly marked draft; no overlap with training/fine-tune data.
- Every candidate run with identical settings; raw per-case outputs saved in `eval/runs/`.
- Report has metrics with intervals, latency, cost, failure analysis, and a clear recommendation tied to the threshold.
- Rerunning the command reproduces the numbers (within noise for stochastic models).

## Pitfalls
- Test set too small or too easy; all cases from one template.
- Leakage: cases copied from the fine-tune data or the RAG prompt examples.
- Changing several things at once; you cannot attribute the change.
- Exact-match scoring punishing correct paraphrases; use `contains`/normalized/judge where appropriate and spot-check.
- Public benchmark scores rarely predict performance on the user's task; test on their data.

## Safety
- Never print or log API keys; read them from env by vault label (SYNUS.md section 5).
- Estimate paid-API cost before running (cases x candidates x tokens x price) and ask if above a trivial amount.
- Eval data may hold personal or confidential data: keep it in the project, never upload to third-party eval services without consent.
- Red-team/adversarial cases are for the user's own systems only. Results are indicative, not a guarantee; for high-stakes uses (medical, legal, financial, hiring) say the model needs expert review and this is not professional advice.
