# Synus local e2e harness

```
bash tests/e2e/run.sh                                  # strict: fails on known bugs (see FINDINGS.md)
E2E_WORKAROUNDS=default-provider bash tests/e2e/run.sh # get past F1, exercise the rest
E2E_CLOUD=only bash tests/e2e/run.sh                   # cloud mode only (no server/node), ~1 minute
E2E_CLOUD=1 bash tests/e2e/run.sh                      # server scenario, then cloud mode
```

**Cloud mode scenario** (docs/SYNUS-API.md "Cloud mode (v3.1)"): own hub (SQLite, random `SYNUS_MASTER_KEY`,
`SYNUS_ALLOW_PRIVATE_HOSTS=1`, `SYNUS_SEARCH_PROVIDER=searxng` + `SYNUS_SEARXNG_URL` = the stub, so `web_search` is
hermetic), stub over plain http (Go on Windows ignores `SSL_CERT_FILE`, so a self-signed cert can not be trusted).
For each api_style (`openai_chat` via provider custom, `anthropic_messages` via provider anthropic + base_url):
register → `POST /api/secrets` `meta.storage:"hub"` + `value` → `/test` lists `stub-model` → `GET /api/models` →
thread + message with `node_id:"cloud"` → `/api/sync` until done. Asserts steps `web_search` + `create_file`, search
results fed back to the model, one `file` event, `/api/files` listing, download is a valid docx containing the
Markdown text, auth headers per wire format, and no plaintext key (or master key) in the hub data dir / DB rows / logs /
browser events. Stub `--script cloud`: web_search → create_file(docx) → final answer.

**Connectors scenario** (docs/SYNUS-API.md "Connectors (v3.2)"): `E2E_CONNECTORS=1` adds it, `E2E_CONNECTORS=only` runs just it
(no server/node, no synus-link build). Starts `fake_mcp.py` (stdlib Streamable HTTP JSON-RPC MCP server, bearer auth, tools
`search_notes` read-only and `create_note` side-effect (verb-first names: the hub trusts a server's readOnlyHint only for connectors with the `read_only` scope, otherwise only names starting with a read verb such as search/list/get count as reads), logs every request incl. the Authorization header), the stub with
`--script connectors` (calls `notes__search_notes`, then `notes__create_note` titled by the `NOTE=<tag>` in the user text, then
answers) and a hub. Flow: register, hub model key, `POST /api/connectors/mcp` (bearer), `/test`, then two cloud chats:
search runs without approval; create raises `approval_request`; the driver approves (tool runs on the fake server) in one run
and denies (tool NOT run, denial fed to the model) in the other. Also asserts the fake server saw the bearer on every
request, no API response / sync event / LLM request / hub log / data dir / live DB row (incl. `connector_audit`) contains the
secret, and the audit table has the calls. If the hub never raises `approval_request` for cloud connector runs the
approval checks are reported as WARN with a "NOT WIRED" banner (unless the side-effect tool ran unguarded, which FAILs).

Runs fully local, no Docker, no real LLM, native Windows (Git Bash), about 3 minutes (the agent cold-starts twice).
WSL was not needed: the Python agent runs on Windows.

What it starts (all on 127.0.0.1, ephemeral ports, temp dir under `%TEMP%`):

1. `stub_llm.py` - OpenAI-compatible stub over https (self-signed; synus-link only accepts https base URLs):
   `/v1/models`, streaming `/v1/chat/completions` and `/v1/messages` (Anthropic), fake SearXNG `/search`; scripted: one `terminal` tool call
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

**Media scenario**: `E2E_MEDIA=1` adds it, `E2E_MEDIA=only` runs just it (hub + stub only, ~30 s, no node/link build). Own hub with
`SYNUS_SKILLS_DIR=agent/overlay/skills`, SearXNG stub, both api_styles. Stub `--script media`: the user text carries `MEDIA=<img|pptx|skills|read>`.
(a) upload a PNG via `POST /api/files`, chat with the `[Attached file: name (file_id: ..)]` line, assert the stub got an image part
(OpenAI chat: content array with `image_url` data URL; Anthropic: `image` block, `source.type=base64`; the hub may re-encode to JPEG, so mime must
match the magic bytes); (b) `create_file` kind pptx -> file event -> download -> zip with `ppt/presentation.xml` and 2 slides; (c) `find_skills
{query:"make slides"}` then `load_skill` (first hit) -> non-empty results, SKILL.md body; (d) `read_file` on an uploaded .pptx and .json returns
their text. A feature the hub does not have yet is reported as `NOT READY: ...` (WARN, never FAIL) with a banner, the rest keeps running.
