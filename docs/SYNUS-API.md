# Synus API contract (v2, web-only pivot)

Single source of truth shared by the hub (`engine-go`), the web app (`web-panel`) and the node daemon (`link/`).
All JSON. Errors: `{"error":{"code":"snake_case","message":"human text"}}` with a matching HTTP status.
Auth: `Authorization: Bearer <session token>` (scripts) or the HttpOnly `synus_session` cookie (browser; cookie
mutations need `X-Synus-CSRF: 1` + same Origin, see "Account & sessions"). Node daemon uses `Authorization: Bearer <node token>`.

The hub never receives plaintext user secrets. Anything named `sealed` is a base64 libsodium
`crypto_box_seal` ciphertext addressed to one node's X25519 public key.

**Sealed envelope (v1, mandatory).** The sealed plaintext is always a JSON envelope, never a bare value, so the hub
cannot redirect a key by editing plaintext metadata:
`{"v":1,"id":"<secret id generated in the browser, ^[A-Za-z0-9_-]{1,64}$>","kind":"model"|"env","provider"?,"base_url"?,"default_model"?,"site_url"?,"value":"<api key>" | {"username","password","extra"},"ts":<unix seconds>}`.
The browser generates `id` and sends it as `POST /api/secrets {id, ...}` (hub uses it as the secret id).
Nodes use ONLY envelope fields; `meta` in frames is display-only. Node rejects if `envelope.id != frame.secret_id`,
`envelope.kind != frame.kind`, or `ts` older than the last accepted envelope for that id (replay). For known providers
a `base_url` is honoured only if present in the envelope.

**Node key pinning.** Each node shows a pubkey fingerprint (`synus-link pubkey --fingerprint`: SHA-256 of the raw
32-byte key, first 20 bytes, base32, groups of 4). The browser pins `{node_id: pubkey}` after the user confirms the
fingerprint once, seals only to pinned nodes, and blocks + warns if the hub ever reports a different pubkey.
`node.pubkey_fingerprint` is included in node objects.

**Signed releases.** Superseded by Updates v3 (see below). Agent bundles and synus-link binaries are listed in a manifest
`{version, sha256, seq, created, file}` signed with an offline Ed25519 release key; nodes pin the public key at install
and reject unsigned, mismatched, or `seq <= last_installed_seq` (no downgrade). Served with header
`X-Synus-Signature` (base64 sig over the canonical manifest JSON) and `X-Synus-Manifest` (base64 manifest).

## Auth & account
| Method | Path | Body | Result |
|---|---|---|---|
| POST | /api/register | `{email, password, name}` | `{token, user}` |
| POST | /api/login | `{email, password}` | `{token, user}` |
| POST | /api/logout | – | 204 |
| GET | /api/me | – | `{user, onboarding:{has_model, has_node, has_agent_name}}` |
| GET/PUT | /api/agent | `{name, avatar:{shape:"orb"|"square"|"blob"|"spark", color:"#rrggbb"}}` | agent profile |
| GET | /api/health | – | `{ok:true, version}` |

`user = {id, email, name, created_at}`

## Nodes (user VPSes)
`node = {id, name, host, port, status, host_fingerprint, pubkey, agent_version, resources:{cpu_pct, mem_used_mb, mem_total_mb, disk_used_gb, disk_total_gb}, last_seen, created_at}`
`status ∈ pending_host_confirm | installing | online | offline | error | updating`

| Method | Path | Body | Result |
|---|---|---|---|
| GET | /api/nodes | – | `{nodes:[node]}` |
| POST | /api/nodes | `{name, host, port, username, auth:{type:"password"|"key", password?, private_key?, passphrase?}}` | 202 `{node}` — hub connects, reads host key, status `pending_host_confirm`. Credentials kept **in memory only** (max 10 min) and never written to disk/DB/logs. |
| POST | /api/nodes/{id}/confirm-host | `{fingerprint}` | 202 `{node}` — must equal the shown SHA256 fingerprint; starts install, then credentials are dropped |
| POST | /api/nodes/join-token | `{name}` | `{node, join_token, command}` — manual one-line install (`curl -fsSL --proto '=https' https://<hub>/install.sh | SYNUS_JOIN_TOKEN=<t> sudo --preserve-env=SYNUS_JOIN_TOKEN bash -s -- --hub https://<hub>`), token valid 30 min, single use |
| DELETE | /api/nodes/{id} | – | 204 (sends `uninstall` to link if online) |
| POST | /api/nodes/{id}/update | `{version?}` | 202 |

Install progress arrives as sync events `node_status` (see below).

## Secrets (BYOK model keys + Env vault)
`secret = {id, kind:"model"|"env", label, meta, nodes:[node_id], created_at, updated_at}`
- `kind=model` meta: `{provider:"openai"|"anthropic"|"openrouter"|"google"|"xai"|"groq"|"deepseek"|"mistral"|"custom", base_url?, default_model?}`; sealed plaintext = the API key string.
- `kind=env` meta: `{site_url, note?}`; sealed plaintext = JSON `{"username":"...","password":"...","extra":"..."}`.

| Method | Path | Body | Result |
|---|---|---|---|
| GET | /api/secrets | – | `{secrets:[secret]}` (never any ciphertext) |
| POST | /api/secrets | `{kind, label, meta, sealed:{<node_id>: "<b64>"}}` | 201 `{secret}`; hub relays each sealed blob to its node (`push_secret`) and keeps the ciphertext only until the node acks, then deletes it |
| PUT | /api/secrets/{id} | `{label?, meta?, sealed?:{<node_id>:"<b64>"}}` | `{secret}` |
| DELETE | /api/secrets/{id} | – | 204 (sends `delete_secret` to nodes) |

## Threads, chat, tasks
`thread = {id, title, node_id, created_at, updated_at}`
`message = {id, thread_id, role:"user"|"assistant"|"system", content, task_id?, created_at}`
`task = {id, thread_id, node_id, title, status:"queued"|"running"|"waiting"|"done"|"failed"|"stopped", mode, model, started_at, finished_at?, steps_done, error?}`

| Method | Path | Body | Result |
|---|---|---|---|
| GET | /api/threads | – | `{threads:[thread]}` |
| POST | /api/threads | `{title?, node_id}` | 201 `{thread}` |
| GET | /api/threads/{id}/messages | – | `{messages:[message]}` |
| DELETE | /api/threads/{id} | – | 204 |
| POST | /api/threads/{id}/messages | `{content, node_id?, model_secret_id?, model?, mode:"fast"|"deep"|"team"}` | 202 `{message, task}` |
| GET | /api/tasks?status= | – | `{tasks:[task]}` |
| POST | /api/tasks/{id}/stop | – | 202 |
| POST | /api/tasks/{id}/respond | `{approval_id, decision:"approve"|"deny", text?}` | 202 |
| GET | /api/schedules | – | `{schedules:[{id,node_id,name,cron,enabled,next_run,last_status}]}` |
| POST | /api/schedules/{id}/enable · /disable | – | 202 |
| GET/PUT | /api/rules | `{rules:[{id, action:"plain language", mode:"auto"|"when_told"|"ask"|"hand_off"}]}` | rules |

## Live sync (browser)
`GET /api/sync` WebSocket. Client sends `{"last_seq_id": N}`; hub replays then streams.
Event: `{seq_id, thread_id?, kind, payload, created_at}`. Kinds:
- `message` — full message object
- `delta` — `{task_id, message_id, text}` streamed assistant text
- `step` — `{task_id, step_id, title, state:"running"|"done"|"error", tool?, detail?, elapsed_ms}`
- `subagent_delta` — `{task_id, subagent_id, goal, state, text?}`
- `approval_request` — `{task_id, approval_id, summary, command?}`
- `task_update` — task object
- `node_status` — `{node, phase?:"connecting"|"installing_deps"|"installing_agent"|"starting"|"done", log_line?}`
- `secret_ack` — `{secret_id, node_id, ok, error?}`

## Node daemon (synus-link ↔ hub)
| Method | Path | Notes |
|---|---|---|
| POST | /api/node/register | `{join_token, pubkey, agent_version, hostname}` → `{node_id, node_token}`; node_token stored hashed by hub |
| GET | /api/node/link | WebSocket, `Authorization: Bearer <node_token>` |
| GET | /api/node/bundle?version= | agent tarball (+ `X-Synus-SHA256` header), node-token auth |
| GET | /install.sh | public bootstrap script |

Link frames (JSON, both directions): `{"id":"<uuid>", "type":"...", "data":{...}}`.
Hub → node: `run {task_id, thread_id, messages, model:{secret_id, provider, model, base_url?}, mode}`,
`stop {task_id}`, `respond {task_id, approval_id, decision, text?}`, `push_secret {secret_id, kind, label, meta, sealed}`,
`delete_secret {secret_id}`, `push_config {rules, agent_name}`, `update {version, sha256}`, `uninstall {}`, `ping {}`.
Node → hub: `hello {node_id, agent_version, resources}`, `ack {ref_id, ok, error?}`, `event {task_id, kind, payload}`
(kinds as browser sync: delta, step, subagent_delta, approval_request, task_update, message),
`schedules {schedules:[...]}`, `resources {...}`, `pong {}`.

## Account & sessions
**Browser auth is cookie-only.** `POST /api/register|login` set `synus_session` (`HttpOnly; Secure; SameSite=Strict;
Path=/`, 30 days). The web app must NOT store the token (no localStorage); it sends requests with
`credentials:"same-origin"` and adds `X-Synus-CSRF: 1` to every non-GET request. Cookie-authenticated
POST/PUT/PATCH/DELETE without that header, with a foreign `Origin`, or with `Sec-Fetch-Site: cross-site|same-site` →
`403 csrf_rejected`. `POST /api/login|register` with a foreign `Origin` → `403 csrf_rejected`. Bearer tokens (the
`token` field of the login/register body) remain for scripts and are exempt from the CSRF header.

**Server-side sessions.** Every token is bound to a session row (`id, user_id, created_at, last_seen_at, user_agent`);
deleting the row revokes the token at once (`401 unauthorized`). Max 50 sessions per user (least recently used pruned).
A suspended account gets `403 account_suspended` on login (only after a correct password) and on any session.

| Method | Path | Body | Result |
|---|---|---|---|
| POST | /api/logout | – | 204; revokes the current session and clears the cookie (cookie callers need `X-Synus-CSRF`) |
| GET | /api/sessions | – | `{sessions:[{id, created_at, last_seen_at, user_agent, current}]}` (most recent first) |
| DELETE | /api/sessions/{id} | – | 204 (clears the cookie if it was the current session); 404 `not_found` |
| POST | /api/account/password | `{current_password, new_password}` | `{revoked_sessions:N}`; revokes all OTHER sessions. 403 `invalid_password`, 400 `weak_password` (8-72 bytes), 429 `rate_limited` |
| DELETE | /api/account | `{password}` | 204; permanently deletes the account and all data (see below), clears the cookie. 403 `invalid_password`, 429 |
| GET | /api/announcements | – | `{announcements:[announcement]}` active only (any logged-in user) |

`GET /api/me` additionally returns `is_admin` (bool).

Account deletion: online nodes are sent `uninstall {}` (best effort, ≤5 s) and disconnected; then the user row, sessions,
flags, agent profile, nodes + node/join tokens, secret metadata + pending sealed blobs + pending deletes, tasks,
schedules, rules and the per-user vault (threads, messages, chunks, sync events) are removed. The email can register again.

## Admin
Admins are the first account ever registered on the deployment (promoted once; never re-promoted automatically if it
is deleted) plus any email in `SYNUS_ADMIN_EMAILS` (comma/space separated, evaluated per request). All routes need a
session and answer `401 unauthorized` without one and `403 forbidden` for non-admins. Admin routes expose account
metadata and counts only: there is no admin access to secrets, sealed blobs, chats or tokens.

| Method | Path | Body | Result |
|---|---|---|---|
| GET | /api/admin/stats | – | `{users, suspended_users, nodes:{online, total}, tasks_today}` (tasks since 00:00 UTC) |
| GET | /api/admin/users?q=&limit=50&offset=0 | – | `{users:[admin_user], total}`; `q` = case-insensitive substring of email/name; limit 1-200 |
| POST | /api/admin/users/{id}/suspend | – | `admin_user`; revokes all the user's sessions and drops their node links. 409 `cannot_suspend_admin` (self/admins), 404 |
| POST | /api/admin/users/{id}/unsuspend | – | `admin_user` |
| GET | /api/admin/announcements | – | `{announcements:[announcement]}` (active and inactive) |
| POST | /api/admin/announcements | `{title, body?, level?:"info"|"warn", active?:true}` | 201 `announcement`; 400 `invalid_title` (1-120), `invalid_body` (≤4000), `invalid_level` |
| PUT | /api/admin/announcements/{id} | any of `{title, body, level, active}` | `announcement`; 404 |
| DELETE | /api/admin/announcements/{id} | – | 204; 404 |

`admin_user = {id, email, name, created_at, is_admin, suspended, nodes}` ·
`announcement = {id, title, body, level, active, created_at, updated_at}` (body is plain text; render it as text).

Suspension effects: login → `403 account_suspended`; existing sessions revoked; `GET /api/node/link` for the user's
nodes → `403 account_suspended`, so they receive no new runs (node-local schedules on the user's own VPS keep running
offline and cannot report back until unsuspended).

## Response headers
All responses: `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`,
`Cross-Origin-Opener-Policy: same-origin`, `X-Frame-Options: DENY`, a minimal `Permissions-Policy` (camera, mic,
geolocation, payment, usb, ... disabled), and `Strict-Transport-Security: max-age=31536000` on HTTPS (direct TLS, or
`X-Forwarded-Proto: https` with `SYNUS_TRUST_PROXY=1`). Web app CSP: `default-src 'self'; script-src 'self'
<sha256 of each inline script in the built index.html, computed at startup>; style-src 'self' 'unsafe-inline';
img-src 'self' data: blob:; font-src 'self'; connect-src 'self' wss: https:; frame-ancestors 'none'; base-uri 'none';
form-action 'self'; object-src 'none'`. `/api/*`, `/ws`, `/install.sh`: CSP `default-src 'none'; frame-ancestors 'none'`
and `Cache-Control: no-store`. `/_app/immutable/*`: `public, max-age=31536000, immutable`; other web files: `no-cache`.

## Projects & multi-server (v2.1)

Goal: a user can have many servers. Work is organised in **projects**; each project lives on exactly one
server at a time (so two servers never edit the same files), while **memory is unified in the hub** and
shared with every server.

`project = {id, name, slug, node_id|null, status:"active"|"archived", created_at, updated_at}`
- `node_id = null` means "Auto": the hub picks a server when the first task starts and then pins it.
- Project files live on its server at `~/synus/projects/<slug>/`.
- `thread.project_id` (nullable) links chats to a project. Threads without a project are "quick chats".

| Method | Path | Body | Result |
|---|---|---|---|
| GET | /api/projects | – | `{projects:[project]}` |
| POST | /api/projects | `{name, node_id?}` | 201 `{project}` |
| PUT | /api/projects/{id} | `{name?, node_id?, status?}` | `{project}` — moving `node_id` is only allowed when no task of the project is running (409 `project_busy`) |
| DELETE | /api/projects/{id} | – | 204 (threads keep history, `project_id` set null) |
| POST | /api/threads | `{title?, node_id?, project_id?}` | as before + `project_id` |
| POST | /api/threads/{id}/messages | `{..., node_id?: "<id>"|"auto"}` | as before; `auto` (default when omitted) = project's node, else best server |

**Server choice ("auto").** Among the user's online servers that hold an acked model key: prefer the project's
pinned server; otherwise pick the lowest load score (`running tasks*30 + cpu_pct*0.5 + mem_used_pct*0.5`,
skip servers with `disk_free < 2 GB` or `mem_used_pct > 90`). If none is available → 409 `no_server_available`
with a human message ("Connect a server in Settings → Servers").

**Pinned project.** If a project is already on a server, a message that names a different `node_id` gets `409 project_pinned` ("this project lives on another server; move it first"). Send `auto`, or the project's own server, or move the project first with `PUT /api/projects/{id}` (allowed only when no task is running).

**Project lock.** At most one running task per project at a time across all servers (new tasks queue as
`queued` and start when the previous finishes). Quick chats are not locked.

**Unified memory.** The hub is the memory of record: all messages + task summaries are indexed (full-text, and
vectors when available) per user. Every `run` frame gets `context: {memory: [{source, text}], project:{id,name,slug}|null, servers:[{id,name,status}]}`
(top relevant snippets, capped ~6 KB) so any server continues with the same memory. When a task finishes, the
node sends `event task_summary {task_id, summary}` (≤ 2 KB) which the hub stores and indexes.

Each memory snippet has a `source`: `"message"` (a chat message) or `"task_summary"` (a finished task's summary). Snippets are at most 1200 characters each, and the memory section is about 6 KB in total.

**Cross-server delegation.** A running agent can hand a sub-task to another of the user's servers:
node → hub `delegate {task_id, goal, target:"auto"|"<node_id>", project_slug?, request_id}` (`request_id` is an idempotency key, same value on a retry of an unanswered request; the hub should dedupe on it per node) → hub creates a child task
(`parent_task_id`) on the chosen server and replies `delegate_ack {task_id, child_task_id, node_id}`; when the child
finishes the hub sends `delegate_result {task_id, child_task_id, status, summary}` to the parent's node.
Child tasks appear in the UI under the parent. Delegation never moves a project: the child works in its own
scratch dir unless `project_slug` belongs to a project pinned to that server.
On the node, the agent uses the `synus-delegate` CLI, which talks to synus-link over a local unix socket (see "Delegation socket" below). It is documented in SYNUS.md.

**Onboarding is skippable.** `GET /api/me` onboarding flags stay; the web app lets users skip any step and
shows a setup checklist instead of blocking. Sending a message without any usable server returns 409
`no_server_available`.

**Task fields (v2.1).** A `task` may also carry these fields. They are left out when empty.
- `project_id`: the project the task belongs to.
- `parent_task_id`: for a delegated child task, the id of the parent task.
- `summary`: the summary the node sent when the run ended (at most 2 KB).

**Refused delegation.** If the hub will not start a delegated task, it answers the node's `delegate` frame with a plain `ack`, not a `delegate_ack`:

```
ack {ref_id, ok:false, error, code}
```

- `ref_id`: the id of the `delegate` frame.
- `error`: short text for the agent.
- `code`: a machine-readable reason:

| code | Meaning |
| --- | --- |
| `invalid_request` | The frame is malformed, or `target` or `project_slug` is too long |
| `invalid_goal` | The goal is empty or longer than 8000 characters |
| `task_not_found` | The parent task is not one of your tasks on the calling server |
| `task_finished` | The parent task already finished |
| `delegation_depth` | The depth limit of 3 is reached |
| `too_many_children` | The parent already has 8 unfinished children |
| `project_not_found` | No project has that `project_slug` |
| `project_unpinned` | The project is not on any server yet |
| `project_conflict` | The project lives on a different server than `target` |
| `project_busy` | The project has a running or queued task |
| `node_not_found` | `target` is not one of your servers |
| `node_not_ready` | `target` has not finished installing |
| `node_offline` | `target` is offline |
| `no_server_available` | `target` is `auto` and no server qualifies |
| `no_model` | The chosen server has no model key |
| `model_required` | The chosen model key has no default model |
| `internal` | A hub error. Try again. |

A success is a `delegate_ack {task_id, child_task_id, node_id, ref_id, ok:true}`.

**Delegation socket.** `synus-delegate` reaches synus-link through a unix socket. Each connection carries one JSON request and one JSON answer.

| Where | Socket | Permissions |
| --- | --- | --- |
| Installed node (`SYNUS_SPOOL` is set) | `/run/synus-link/link.sock` | Directory `0750`, owner `synus-link`. Socket `0660`, group `synus-spool` (or `SYNUS_SOCK_GROUP`). |
| Development (one user) | `$SYNUS_HOME/run/link.sock` | Directory `0700`, socket `0600`. |

- Installed nodes use `/run` because synus-link cannot write the agent home (`ProtectHome=true`). The `$SYNUS_HOME/run/link.sock` path from the earlier contract text applies only to development.
- Every connection is checked with `SO_PEERCRED` (Linux) before any byte is read. Only the link user and the agent user (`synus` by default) are served, whatever the file modes say.
- The CLI looks in this order: `$SYNUS_LINK_SOCK`, `$SYNUS_HOME/run/link.sock`, `/run/synus-link/link.sock`, `~/.synus/run/link.sock`. Set `SYNUS_LINK_SOCK` to override the path.
- The socket never carries secrets or keys. It sends a goal, a target and a slug in, and a child id, a status and a summary out.

**Known gaps (v2.1).**
- **An offline server can hold the project lock.** If the server running a task goes offline, the task stays `running`. Nothing fails it on disconnect, and a stop cannot reach the node. The project stays locked: new tasks queue, and moving the project returns 409 `project_busy`. The lock clears when the node reconnects and reports the task's end, or when a stop reaches the node.
- **Queued tasks wait after a hub restart.** The hub does not start queued project tasks at boot. A queued task starts when the running task of its project finishes, or when another task is sent to that project.

## Updates v3 (supersedes "Signed releases" above)

Owner decision (2026-11-11): no release signing keys. **Push to `main` → Coolify rebuilds the hub image → the
image builds the agent package and synus-link binaries itself → every connected server updates automatically.**
Trust model: the hub (over HTTPS) is the source of updates; integrity is a sha256 checked against what the hub
announces. A compromised hub could push code to nodes — accepted trade-off; protect the hub/Coolify/GitHub accounts.

- **Build:** the hub Dockerfile builds `synus-agent-<version>.tar.gz` (from `agent/` via
  `agent/scripts/synus/build_bundle.sh`) and `synus-link-linux-{amd64,arm64}` and writes `/app/releases/manifest.json`
  `{agent:{version, file, sha256}, link:{version, "linux-amd64":{file,sha256}, "linux-arm64":{file,sha256}}}`.
  `version` = `<SYNUS_VERSION>+<short git commit or content hash>` so every push produces a new version.
  No `releases/` folder in git, no `.sig`/`.manifest.json` sidecars, no `__SYNUS_RELEASE_PUBKEY__` stamping.
- **Serving:** `GET /api/node/bundle?version=latest` and `GET /api/node/link-binary?os=linux&arch=…` return the file
  with `X-Synus-Version` + `X-Synus-SHA256`. `GET /api/node/release` (node token or join token) returns the manifest.
  `/install.sh` is served as-is with only `__SYNUS_HUB_URL__` substituted. A `/data/bundles/manifest.json` (same
  format) overrides the built-in one if present.
- **Auto-update:** on each node `hello` (and when the hub starts with a new version) the hub compares the node's
  `agent_version` / `link_version` with the manifest and sends `update {component:"agent"|"link", version, sha256}`.
  At most 5 nodes update at once; others wait. The node downloads, checks sha256, installs side by side, health-checks,
  and rolls back automatically on failure (reports `ack ok:false` with a code). A node that failed a version doesn't
  retry it until the next version.
- **Link self-update:** `update {component:"link"}` → link downloads + verifies the binary into its state dir and asks a
  root-owned systemd path unit to swap `/usr/local/bin/synus-link` and restart the service (no sudo for link).
- **`hello`** carries `agent_version` and `link_version`.

## Cloud mode: use your own model keys without a server (v3.1)

Owner decision (2026-11-11): users can add model keys and use Synus **without any server**. Those keys are stored
**encrypted on the hub** and the hub runs a built-in agent. (Keys added "for my server" keep the sealed,
server-only path above.) Honest copy for users: "Stored encrypted on Synus so it can run your requests. Prefer
that only your own server can unlock it? Connect a server and choose 'Locked to my server'."

### Hub-stored model keys
`secret.meta.storage = "hub" | "node"` (default "node" for existing). For `storage:"hub"`:
`POST /api/secrets {id, kind:"model", label, meta:{storage:"hub", provider, api_style, base_url?, default_model?, extra_headers?}, value:"<api key>"}`
— plaintext over HTTPS only; hub encrypts with envelope encryption (random 256-bit data key per secret, AES-256-GCM,
data key wrapped by a KEK derived from SYNUS_MASTER_KEY via HKDF; AAD = user_id|secret_id). Never returned, never
logged. `PUT` accepts a new `value`. Decrypted only in memory for a request.
- `provider`: openai | anthropic | openrouter | google | xai | groq | deepseek | mistral | together | fireworks | ollama | custom
- `api_style`: `openai_chat` (/v1/chat/completions) | `openai_responses` (/v1/responses) | `anthropic_messages` (/v1/messages) — default by provider; custom requires base_url (https; http allowed only if SYNUS_ALLOW_PRIVATE_HOSTS=1).
- `POST /api/secrets/{id}/test` → `{ok, models?:[...], error?}` (lists models when the API supports it).
- `GET /api/models` → `{models:[{secret_id, provider, model, label, storage}]}` (hub-stored: live/cached model list or default_model; node-stored: default_model).

### Hub agent ("Synus cloud")
- `POST /api/threads/{id}/messages` with `node_id:"cloud"` → runs on the hub. With `node_id` omitted/"auto": servers first (if any usable), else cloud if the user has a hub-stored key, else 409 `no_server_available`.
- Same task + sync events as server runs (`delta`, `step`, `task_update`, `message`, `approval_request`), `task.node_id = "cloud"`.
- Tool loop (max 12 steps, 10 min wall clock, per-user concurrency 2). Tools:
  - `web_search {query, max_results≤8}` — default provider DuckDuckGo HTML (no key); optional `SYNUS_SEARCH_PROVIDER` = brave|tavily|searxng with key/URL env.
  - `fetch_url {url}` — HTTPS/HTTP GET, SSRF-guarded (no private/loopback/metadata IPs, re-check after redirects), 2 MB cap, HTML→text.
  - `create_file {kind:"docx"|"pdf"|"xlsx"|"md"|"csv"|"txt"|"html", filename, content}` — content is Markdown for docx/pdf/html/md, rows for xlsx/csv; produces a downloadable file.
  - `read_file {file_id}` — read back a user's uploaded/generated file (text extraction for txt/md/csv/docx/pdf).
- Memory: same unified memory context as server runs.
- Model call errors surface as a readable `step` error + failed task (no key material in messages).

### Files
`file = {id, name, mime, size, created_at, task_id?, thread_id?}`
| Method | Path | Notes |
|---|---|---|
| GET | /api/files?thread_id= | list |
| POST | /api/files | multipart upload (≤ 20 MB, per-user quota 500 MB) — usable as chat attachments |
| GET | /api/files/{id}/download | `Content-Disposition: attachment` |
| DELETE | /api/files/{id} | 204 |
Storage: Postgres `bytea` when DATABASE_URL is set, else `/data/files/<user>/<id>` (`SYNUS_FILES_DIR` overrides). Event kind `file` `{task_id, file}` when the agent creates one.
Upload: multipart field `file` (+ optional field `thread_id`). Errors: 413 `file_too_large` (20 MB) / `quota_exceeded` (500 MB per user), 400 `empty_file`, 404 `not_found` (unknown thread), 503 `files_unavailable`. Downloads always send `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff` and a sandboxing CSP.
Cloud runs: 429 `too_many_runs` when the user already has 2 in flight; 503 `cloud_unavailable` when the hub has no model-key service; 400 `no_model` / `model_required` / `model_unavailable`. A thread created with `node_id:"cloud"` keeps running in the cloud when later messages omit `node_id`. Cloud tasks carry no `project_id` (they hold no project lock); the thread's project still feeds the memory context. Stop: `POST /api/tasks/{id}/stop` works the same (202; a task orphaned by a hub restart is closed as `stopped`). Search env: `SYNUS_SEARCH_PROVIDER` (brave|tavily|searxng), `SYNUS_SEARCH_API_KEY` (brave, tavily), `SYNUS_SEARXNG_URL`; `SYNUS_ALLOW_PRIVATE_HOSTS=1` lifts the fetch_url SSRF deny-list (dev only).

## Connectors (v3.2): Gmail, Calendar, Drive, GitHub, any MCP server

Users connect their accounts once; both the **cloud agent** and **agents on their servers** can use them.
OAuth tokens never leave the hub: servers reach connectors through the hub's MCP endpoint.

`connector = {id, type, label, status:"connected"|"expired"|"error", account?, scopes:[...], created_at}`
Types:
- `google` (one OAuth grant, user picks scopes): Gmail (read, draft, send), Calendar (read, create/update events),
  Drive (search, read, upload). Enabled only when the hub has `SYNUS_GOOGLE_CLIENT_ID` / `SYNUS_GOOGLE_CLIENT_SECRET`.
- `github` (OAuth app: repos, issues, PRs) — `SYNUS_GITHUB_CLIENT_ID` / `SYNUS_GITHUB_CLIENT_SECRET`.
- `mcp` (remote MCP server, Streamable HTTP or SSE): `{url (https), auth: none|bearer|header, secret}` — covers Notion,
  Linear, Slack, etc. that publish hosted MCP servers.

| Method | Path | Notes |
|---|---|---|
| GET | /api/connectors | list + `available:[{type, enabled, scopes_available}]` |
| POST | /api/connectors/{type}/start | `{scopes?, label?}` → `{auth_url}` (OAuth: PKCE + state, redirect to `${public_url}/api/connectors/oauth/callback`) |
| GET | /api/connectors/oauth/callback | finishes OAuth, stores tokens encrypted (same envelope scheme as hub keys), redirects to `/settings/connectors?connected=<type>` |
| POST | /api/connectors/mcp | `{label, url, auth, secret?}` → 201 connector (lists tools on create; fails clearly if unreachable) |
| DELETE | /api/connectors/{id} | revoke at provider when possible + delete tokens |
| POST | /api/connectors/{id}/test | `{ok, tools:[name]}` |
| GET | /api/connectors/catalog | `{version, catalog:[entry]}` from `connectors-catalog/catalog.json` (entries with a templated `mcp_url` carry `url_template:true` and `params:[placeholder names]`) |
| POST | /api/connectors/catalog/{id}/connect | `{secret?, label?, scopes?, params?}`. `remote_oauth` → 200 `{auth_url}` (generic MCP OAuth: protected-resource + authorization-server discovery, dynamic client registration, PKCE; same callback). `remote_key` → 201 connector (key sent per the entry's `auth_header`/`key_label`). `node_local` → 501 `node_local_not_supported`. `params` fills `{x}`/`<x>` placeholders; host placeholders accept hostnames only, path placeholders slugs only, then the normal https + SSRF checks run |
| POST | /api/connectors/mcp | with `auth:"oauth"` answers 200 `{auth_url}` instead (also `POST /api/connectors/mcp/start {url,label?,scopes?}`) |

Connector errors use the standard error shape; codes include `provider_disabled` (503), `public_url_required` (503),
`invalid_request` (400, incl. SSRF-blocked URLs), `label_taken` (409), `mcp_unreachable` (502), `discovery_failed` (502),
`dcr_unsupported` (422), `connector_not_found` (404). The OAuth callback redirects to `/settings/connectors?connected=<type>`
or `?error=<code>` (`invalid_state`, `access_denied`, `exchange_failed`, ...). Responses never contain tokens or secrets;
`mcp_url` is returned without its query string.

**Tools exposed** (names are stable): `gmail_search`, `gmail_read`, `gmail_draft`, `gmail_send`*, `calendar_list`,
`calendar_create_event`*, `calendar_update_event`*, `drive_search`, `drive_read`, `drive_upload`*, `github_search`,
`github_read`, `github_create_issue`*, `github_comment`* plus every tool of connected `mcp` connectors (prefixed
`<label>__<tool>`). *Side-effect tools require an approval (`approval_request`) unless the user's permission rules say
"auto" for that action.

**For servers:** the hub serves an MCP endpoint `POST /api/mcp` (Streamable HTTP) authenticated with a per-node
connector token (`Authorization: Bearer <token>`), scoped to that node's user. synus-link receives
`push_config {..., mcp:{url, token}}` and writes an `mcp_servers.synus-connectors` entry (HTTP transport) into the
agent's config.yaml, token stored in `.env` (0600) referenced by env var. Rotating: hub issues a new token on each
link (re)connect. The cloud agent calls the same tool registry in-process.
Every connector call is audit-logged (user, tool, connector, task, time — never message bodies).
