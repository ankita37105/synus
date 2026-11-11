# Synus local e2e harness

```
bash tests/e2e/run.sh                                  # strict: fails on known bugs (see FINDINGS.md)
E2E_WORKAROUNDS=default-provider bash tests/e2e/run.sh # get past F1, exercise the rest
```

Runs fully local, no Docker, no real LLM, native Windows (Git Bash), about 3 minutes (the agent cold-starts twice).
WSL was not needed: the Python agent runs on Windows.

What it starts (all on 127.0.0.1, ephemeral ports, temp dir under `%TEMP%`):

1. `stub_llm.py` - OpenAI-compatible stub over https (self-signed; synus-link only accepts https base URLs):
   `/v1/models`, streaming `/v1/chat/completions`; scripted: one `terminal` tool call
   (`mkdir -p ~/synus/projects/demo && echo hello > .../hello.txt`), then a final answer. Logs every request.
2. `synus-hub` (built fresh, SQLite in temp, `SYNUS_ALLOW_PRIVATE_HOSTS=1`, random `SYNUS_TOKEN_SECRET`).
3. `install_overlay.sh` into a temp `SYNUS_HOME`, `synus-link register --insecure-dev` + `run` (built fresh),
   real `synus gateway run` (agent venv `<dev>\.venvs\synus-agent`, HOME pointed at a temp dir so `~/synus` is temp).
4. `driver.py` plays the browser (PyNaCl sealed box, `/api/sync` websocket) and systemd (performs the agent restarts
   synus-link requests through `link/ctl/restart-agent`).

Builds retry up to 4 times, 20 s apart, because other people edit the tree. `E2E_SKIP_BUILD=1` reuses binaries.
Exit code: 0 pass, 1 check failed, 2 driver crash, 3 build failed. On failure the run dir is kept and logs are copied
to `tests/e2e/.last-run/` (git-ignored). All child processes are killed by the driver and, as a backstop, by run.sh's trap.

Needs: Go + WinLibs gcc (CGO for the hub), the agent tree at `agent/` in this repo and a venv with PyNaCl, websockets,
cryptography (all already in it). Override with `E2E_AGENT_REPO` / `E2E_AGENT_VENV`.
