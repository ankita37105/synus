# Synus local e2e harness

```
bash tests/e2e/run.sh                                  # server (node) scenario, strict, ~6 minutes
E2E_CLOUD=only bash tests/e2e/run.sh                   # cloud mode only (no server/node), ~1 minute
E2E_CLOUD=1 E2E_CONNECTORS=1 bash tests/e2e/run.sh     # server scenario, then cloud mode and connectors
```

There are no product workarounds: a plain run must pass. The only accommodation is environmental (on Windows the agent
trusts the stub's self-signed cert through a per-provider `ssl_ca_cert`, see FINDINGS.md F3).

**Server (node) scenario**: the overlay is installed with `approvals.mode: manual`; link runs with `SYNUS_PRIV_SPOOL`
(a temp stand-in for `/var/spool/synus-broker`, so the node announces `privileged`), `SYNUS_OUTBOX` and HOME = the agent's
HOME. After the basic chat (model key sealed to the node, deltas, steps, rename push_config, no plaintext key anywhere)
`node_extras()` drives, each on its own thread and task (stub `--script node`, scenario chosen by a `NODE=<kind>` token in
the user text; see the stub docstring):
- approvals in manual mode: a dangerous command (`chmod 777`) raises an `approval_request` with the choices
  once/session/always/deny; unknown choice is `400 invalid_choice`; deny runs nothing and does not persist; once covers one
  command only; session lets the second command in the run through without a card; always is remembered for a later run;
- stop (`POST /api/tasks/{id}/stop` ends a `sleep 90` tool call as `stopped` in well under 45 s);
- steer (a message posted while the run works is accepted as part of the running task, the agent confirms
  "Your message reached the agent", the model sees the text in a later request);
- file return (the agent writes `~/synus/outbox/<task>/e2e-report.txt` -> `file` event, `/api/files` listing, download);
- attachments (`[Attached file: ... (file_id: ..)]` -> downloaded to `~/synus/inbox/<task>/`, named in the run input, the agent reads it);
- clarify (`clarify_request` with question and choices; answering with `decision:"answer"` reaches the model);
- cron (a schedule created with `POST /api/schedules`, run now; its output lands in the server's "Scheduled" thread, `/runs`
  lists it; takes up to a minute because the agent's scheduler ticks every 60 s);
- agent admin proxy (`/api/nodes/{id}/agent/synus/doctor`, `/synus/skills`, `/synus/platforms`; a path off the allowlist is
  `403 not_allowed`; `agent-config` reports the approvals mode);
- privileged request (the agent runs `synus-link priv apt.install nginx` through the link's local socket: `approval_request`
  kind `privileged`, choices exactly once/deny, `always`/`session` refused with `400 invalid_choice`, deny reaches the agent,
  nothing is queued in the spool). The root broker itself is Linux-only and is not run here, so the "once" path is not covered;
- hub LLM proxy (a hub-stored key, `storage:"hub"`, selected for a server run: the hub proxies the model call with the real
  key to a plain-http stub, and the key is nowhere on the node: config, `.env`, home, agent and link logs).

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

Runs fully local, no Docker, no real LLM, native Windows (Git Bash), about 6 minutes for the node scenario (the agent cold-starts twice).
WSL was not needed: the Python agent runs on Windows.

What it starts (all on 127.0.0.1, ephemeral ports, temp dir under `%TEMP%`):

1. `stub_llm.py` - OpenAI-compatible stub over https (self-signed; synus-link only accepts https base URLs):
   `/v1/models`, streaming `/v1/chat/completions` and `/v1/messages` (Anthropic), fake SearXNG `/search`; scripted: one `terminal` tool call
   (`mkdir -p ~/synus/projects/demo && echo hello > .../hello.txt`), then a final answer. Logs every request.
2. `synus-hub` (built fresh, SQLite in temp, `SYNUS_ALLOW_PRIVATE_HOSTS=1`, random `SYNUS_TOKEN_SECRET`).
3. `install_overlay.sh` into a temp `SYNUS_HOME`, `synus-link register --insecure-dev` + `run` (built fresh),
   real `synus gateway run` (agent venv `$E2E_AGENT_VENV` (default `agent/.venv`), HOME pointed at a temp dir so `~/synus` is temp).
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
