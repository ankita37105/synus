# Source: huggingface/skills

- Repository: https://github.com/huggingface/skills
- Commit: 25910b3d0ba31a2ba102f901cdc9e008c278a69c
- License: Apache-2.0 (root `LICENSE` of the repo), copied to `LICENSE` in this folder. No skill folder has its own license file. `huggingface-llm-trainer` frontmatter says `license: Complete terms in LICENSE.txt`, but upstream ships no such file; the repo's Apache-2.0 license applies.
- Imported: 2026-11-11

## Imported skills

Files copied unchanged, except that the `description` frontmatter of `huggingface-papers`, `huggingface-local-models`, `huggingface-spaces`, `huggingface-llm-trainer`, `huggingface-tool-builder`, `transformers-js` and `huggingface-community-evals` was shortened to fit about 200 characters.

| Skill | Upstream path |
| --- | --- |
| huggingface-papers | skills/huggingface-papers |
| huggingface-local-models | skills/huggingface-local-models |
| huggingface-spaces | skills/huggingface-spaces |
| huggingface-gradio | skills/huggingface-gradio |
| huggingface-llm-trainer | skills/huggingface-llm-trainer |
| trl-training | skills/trl-training |
| huggingface-tool-builder | skills/huggingface-tool-builder |
| transformers-js | skills/transformers-js |
| huggingface-community-evals | skills/huggingface-community-evals |

## Not imported

- `hf-cli`: the SKILL.md tells you to install the `hf` CLI with `curl -LsSf https://hf.co/cli/install.sh | bash -s`. `pip install -U huggingface_hub` does the same job safely, and the imported skills use it.
- `train-sentence-transformers`: `references/hf_jobs_execution.md` gives the same `curl ... install.sh | bash` install line. The rest looked clean, so a re-import is easy if upstream drops that line.
- `huggingface-datasets`: its "Agent Traces" section tells the agent to upload raw agent session logs (`~/.claude/projects`, `~/.codex/sessions`) to Hugging Face datasets. The section itself warns that these logs can contain secrets and PII. It also depends on `hf-cli`.
- Not in the requested list and not reviewed: `hf-cloud-*` (AWS SageMaker), `hf-mem`, `huggingface-best`, `huggingface-lora-space-builder`, `huggingface-paper-publisher`, `huggingface-trackio`, `huggingface-vision-trainer`, `huggingface-zerogpu`.

## Notes

- All skills talk only to Hugging Face (huggingface.co, hf.co, datasets-server.huggingface.co), GitHub, arXiv, PyPI/npm, jsDelivr and similar public package hosts. A Hugging Face token (`HF_TOKEN`) is sent only to Hugging Face endpoints, and to HF Jobs as a job secret.
- `huggingface-llm-trainer` runs on Hugging Face Jobs, which need a paid HF plan (PRO, Team or Enterprise) and bill GPU time by the hour. The skill says so and includes `scripts/estimate_cost.py`. It tells the agent to submit a job as soon as the user asks for training, so confirm the estimated cost with the user first. It uses an `hf_jobs()` MCP tool that Synus does not ship, so use the `hf jobs` CLI instead. Its GGUF conversion clones llama.cpp from GitHub and runs `apt-get install build-essential cmake` inside the job container.
- `huggingface-spaces`: Gradio and Docker Spaces need a paid HF plan. Free accounts can host up to 2 ZeroGPU Spaces, and Static Spaces are free. Dedicated GPU hardware is billed by the hour. The skill says all of this. The dev-mode section creates an SSH key in `~/.ssh/hf_dev` with no passphrase and uploads the public key to HF settings. It recommends `hf skills add hf-cli`, which is not imported here.
- `huggingface-community-evals` hands off to a `hugging-face-jobs` skill and to `~/code/community-evals`. Neither exists in Synus. Its `inspect_eval_uv.py` route uses HF Inference Providers, which may bill the HF account.
- `huggingface-papers`: the write endpoints (claim authorship, index paper, update links) change public data on hf.co. Ask the user before using them.
- `huggingface-local-models` overlaps with `ai-ml/local-llm-serving-ollama` but uses llama.cpp and GGUF rather than Ollama. `huggingface-gradio` also overlaps with `huggingface-spaces/references/gradio.md`.
- `transformers-js` examples import the library from cdn.jsdelivr.net, which is not version-pinned in `SKILL.md`.
