---
name: local-llm-serving-ollama
description: "Install Ollama user-level on the VPS, pick a model that fits RAM/CPU, serve it on localhost as a service, and expose an OpenAI-compatible API."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [ai, ml, llm, ollama, local-llm, inference, gguf, openai-compatible, systemd]
    related_skills: [rag-pipeline-build, model-evaluation-harness, vps-deploy-caddy, docker-compose-app]
---

# Local LLM serving with Ollama

Use when the user wants a free, private model running on their own server: for a chatbot, RAG, summarization jobs, classification, or as a cheap fallback for paid APIs.

## 1. Ask for (once)
- Purpose (chat, code, embeddings, extraction) and languages. This picks the model family.
- Who calls it: only local scripts/apps on this VPS (default), or other machines (needs auth + proxy).
- Latency/quality expectations. Be honest: a CPU-only VPS gives a few tokens/second on 7-8B models.

## 2. Check the hardware first
```bash
nproc; free -h; df -h ~; lscpu | grep -E 'Model name|Flags' | head -2
command -v nvidia-smi && nvidia-smi --query-gpu=name,memory.total --format=csv
```
Rule of thumb for 4-bit (Q4_K_M) GGUF: RAM needed ~ params(B) x 0.6 GB + 1-2 GB context. 4 GB RAM: 1-3B models; 8 GB: up to 7-8B; 16 GB: up to ~14B; 32 GB+: 30B-class. Leave 1-2 GB for the OS and the user's other services.

Starter picks (check `https://ollama.com/library` for current tags): `llama3.2:3b`, `qwen2.5:3b`/`qwen2.5:7b`, `gemma2:2b`, `mistral:7b`, `phi3.5`, coding `qwen2.5-coder:7b`, embeddings `nomic-embed-text` or `mxbai-embed-large`. Check each model's license before commercial use.

## 3. Install
Preferred (system install, needs root): the official script creates a system service.
```bash
sudo -n true 2>/dev/null && echo "sudo ok"   # if ok, ASK the user before running:
# curl -fsSL https://ollama.com/install.sh | sh
```
Rootless (no sudo): download the release tarball into `~/.local`.
```bash
mkdir -p ~/.local/ollama && cd ~/.local/ollama
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
# Newer releases ship .tar.zst (needs zstd), older ones .tgz; check github.com/ollama/ollama/releases
if curl -fL -o ollama.tar.zst "https://ollama.com/download/ollama-linux-${ARCH}.tar.zst"; then
  tar --use-compress-program=unzstd -xf ollama.tar.zst && rm ollama.tar.zst   # zstd missing? ask user: sudo apt-get install -y zstd
else
  curl -fL -o ollama.tgz "https://ollama.com/download/ollama-linux-${ARCH}.tgz" && tar -xzf ollama.tgz && rm ollama.tgz
fi
./bin/ollama --version
```
Docker alternative: `docker run -d --name ollama -p 127.0.0.1:11434:11434 -v ollama:/root/.ollama ollama/ollama` (always bind to 127.0.0.1).

## 4. Run as a user service
`~/.config/systemd/user/ollama.service`:
```ini
[Unit]
Description=Ollama (Synus)
After=network-online.target
[Service]
ExecStart=%h/.local/ollama/bin/ollama serve
Environment=OLLAMA_HOST=127.0.0.1:11434
Environment=OLLAMA_MODELS=%h/synus/models/ollama
Environment=OLLAMA_KEEP_ALIVE=10m
Environment=OLLAMA_NUM_PARALLEL=1
Environment=OLLAMA_MAX_LOADED_MODELS=1
Restart=on-failure
[Install]
WantedBy=default.target
```
```bash
loginctl enable-linger "$USER" 2>/dev/null || echo "linger not allowed: ask user to run 'sudo loginctl enable-linger $USER'"
mkdir -p ~/synus/models/ollama && systemctl --user daemon-reload && systemctl --user enable --now ollama
systemctl --user status ollama --no-pager | head -5; curl -s 127.0.0.1:11434/api/version
```
If 11434 is taken (`ss -ltn | grep 11434`), pick another port and record it.

## 5. Pull, test, tune
```bash
export PATH=$HOME/.local/ollama/bin:$PATH
ollama pull qwen2.5:3b && ollama list
time ollama run qwen2.5:3b "Reply with the word OK." --verbose   # shows eval rate (tokens/s)
curl -s 127.0.0.1:11434/v1/chat/completions -H 'Content-Type: application/json' \
  -d '{"model":"qwen2.5:3b","messages":[{"role":"user","content":"Say hi in 3 words"}]}'
```
- Custom defaults with a Modelfile: `FROM qwen2.5:3b` / `PARAMETER num_ctx 8192` / `PARAMETER temperature 0.2` / `SYSTEM "..."`, then `ollama create <slug>-assistant -f Modelfile`.
- Bigger `num_ctx` costs RAM; raise only as needed.
- Structured output: pass `"format":"json"` (or a JSON schema) to `/api/chat`.
- Any OpenAI SDK works with `base_url="http://127.0.0.1:11434/v1"`, `api_key="ollama"`.

## 6. Remote access (only if asked)
Never expose 11434 directly: it has no auth. Put it behind Caddy with basic auth or a bearer token check (`vps-deploy-caddy`), TLS, and a rate limit; or use an SSH tunnel (`ssh -L 11434:127.0.0.1:11434 synus@<host>`). Ask before opening any port.

## Definition of done
- Service active after `systemctl --user restart ollama`; `/api/version` and a chat completion succeed.
- Measured tokens/s and RAM in use (`ps -o rss= -C ollama`) for the chosen model recorded in `~/synus/projects/<slug>/NOTES.md` with port, model tags, models dir, and how to update.
- If used by an app: the app's request verified end to end.

## Pitfalls
- OOM kills: model too big or several models loaded at once. Check `journalctl --user -u ollama -n 50` and `dmesg` (may need sudo).
- Disk fills up: each model is 1-20 GB. `ollama rm <tag>` unused ones (ask first if the user pulled them).
- Slow first response is model load time; `OLLAMA_KEEP_ALIVE` keeps it warm at the cost of RAM.
- Updating: re-download the release archive, restart the service, re-run the smoke test.
- Small models hallucinate and follow instructions loosely: evaluate with `model-evaluation-harness` before relying on them.

## Safety
- Bind to 127.0.0.1 only; the API has no authentication. Ask before any port, firewall or proxy change.
- Only download from ollama.com / official GitHub releases / Hugging Face repos the user approves; GGUF from unknown sources is untrusted.
- Respect model licenses (some restrict commercial use or user counts); tell the user which license applies.
- Large downloads use bandwidth that may be metered on the VPS: state the size and ask if over a few GB.
- Do not use the model for content that violates SYNUS.md safety rules; outputs are informational, not professional advice.
