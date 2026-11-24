# synus-link

Small Go daemon that runs on a user's VPS and connects it to the Synus hub. The hub never sees plaintext
secrets: the browser seals each secret to this node's X25519 public key, the hub only relays ciphertext, and
synus-link opens it locally and hands it to the agent (Synus Agent, a Hermes Agent fork).

Standalone module: `github.com/synus/link`. Protocol: `docs/SYNUS-API.md` ("Sealed envelope", "Node key pinning",
"Updates v3", "Node daemon").

## Commands

```
SYNUS_JOIN_TOKEN=T synus-link register --hub https://hub [--insecure-dev] [--force]
synus-link run [--debug]
synus-link pubkey [--fingerprint]
synus-link secrets list | run <label> -- <command> [args...]      # also installed as /usr/local/bin/synus-secrets
synus-link delegate [--task ID] [--target auto|ID] [--project SLUG] [--wait] <goal> | wait <child>   # also installed as /usr/local/bin/synus-delegate
synus-link version

# installer / systemd helpers
synus-link apply [--spool DIR]                                      # synus-apply.service, as the agent user
synus-link install-bundle --file F --version V --sha256 HEX         # first install, as the agent user
synus-link set-local [--agent-version V] [--agent-key-stdin]
```

- `register` is the only command that creates the X25519 key (`$SYNUS_LINK_STATE/key`, hex, 0600). It POSTs
  `/api/node/register` `{join_token, pubkey (std base64), pubkey_fingerprint, agent_version, hostname}` and stores
  `{hub_url, node_id, node_token}` in `$SYNUS_LINK_STATE/state.json` (0600). The join token comes from
  `SYNUS_JOIN_TOKEN`; `--join-token` still works but warns (argv is visible in `ps`).
- `run` fails if the key is missing (it never generates one) and warns if the key file is not 0600. It dials
  `wss://hub/api/node/link` with `Authorization: Bearer <node token>`, sends `hello`, `schedules`, then `resources`
  every 30 s (plus a websocket ping), and reconnects with jittered exponential backoff (1 s doubling to 60 s,
  equal jitter, reset after a connection that lived 30 s).
- `pubkey --fingerprint` prints the node key fingerprint (SHA-256 of the raw key, first 20 bytes, base32, groups
  of 4 joined by `-`, e.g. `MZUH-VLPY-MK6X-O3EP-YGFY-5H4O-EAEJ-OFEF`). The installer prints it at the end; the user
  compares it with the one shown in the app before the browser pins the key.
- The hub URL must be https. `http` is accepted only with `--insecure-dev` and only for loopback hosts. All hub
  HTTP calls refuse redirects to non-https URLs, follow at most 5, drop `Authorization` when a redirect changes
  host, and cap response sizes (bundles 1 GiB).

## Accounts, directories, privileges (installed nodes)

| What | Where | Owner / mode |
|---|---|---|
| agent home (`SYNUS_HOME`) | `/home/synus/.synus` | `synus`, 0700 |
| link state (`SYNUS_LINK_STATE`): key, state.json, replay.json, release.json, agent-api-key, rules.json, ctl/, tmp/ | `/var/lib/synus-link` | `synus-link`, 0700 |
| spool (`SYNUS_SPOOL`): jobs/, processing/, results/, blobs/, tmp/ | `/var/spool/synus` | `synus-link:synus-spool`, 2770 |
| mission reports (`SYNUS_MISSIONS_DIR`, both units): `<report key>.json` written by `synus-mission`, read + removed by link | `/var/lib/synus-missions` | `synus:synus-link`, 2770 (files 0640) |
| Bypass grants (`SYNUS_BYPASS_GRANT_DIR`, both units): `<sha256(token)>` = `{"session_key","expires_at"}`, one per run start, removed when the start returns, on stop and on link start | `/run/synus-link/grants` | `synus-link:synus-spool`, 0750 (files 0640) |
| link self-update helper + previous binary | `/usr/local/sbin/synus-link-swap`, `/usr/local/bin/synus-link.prev` | root, 0755 |

synus-link runs as its own system user and never writes the agent home itself. It cannot read it either
(`ProtectHome=true`). Every change inside the agent home is a spool job: link writes `jobs/<seq>-<id>.json`
(0640), the root-defined `synus-apply.path` (`DirectoryNotEmpty=`) starts `synus-apply.service`, which runs
Jobs are FIFO, claimed by apply with an atomic rename into `processing/`, removed even when they fail, and withdrawn on timeout by the same kind of rename (so a job is either withdrawn and never runs, or claimed and its real result is awaited for a short grace period). Files are opened with `O_NOFOLLOW|O_NONBLOCK` and type-checked on the descriptor, so a swapped-in FIFO or symlink cannot hang link. This avoids any confused-deputy file access
Jobs are FIFO, removed even when they fail, and withdrawn on timeout. This avoids any confused-deputy file access
by one account inside a directory the other controls. Files a helper wrote in the agent home reach the chat the
same way: an `export_files` job (as the agent user, same scope rules as development) copies them to
`blobs/helper-*`, link uploads and removes each copy. It also survives the agent's overlay installer, which
`chmod 700`s the agent home on every run.

The agent unit has `InaccessiblePaths=/var/lib/synus-link /var/spool/synus`, so a prompt-injected agent cannot read
the node key, node token, replay or update state. Neither account has sudo. synus-link restarts or stops the agent
by writing `ctl/restart-agent` / `ctl/stop-agent`; root-owned `synus-agent-{restart,stop}.path` units run exactly
`systemctl restart|stop synus-agent.service`. A restart counts as done when `/health/detailed` reports a new `pid`.
That is why link can run with `NoNewPrivileges=true` and an empty capability set. Polkit JS rules were not used:
Ubuntu 22.04 ships polkit 0.105, which has no `rules.d` and cannot scope a grant by unit or verb.

`--allow-apt` is a deprecated no-op (the installer warns and ignores it). The `synus-apt-install` sudo wrapper is gone,
and so are the sudoers drop-in and `NoNewPrivileges=false`: the agent unit always has `NoNewPrivileges=true`. Packages
and other root actions go through `synus-priv` and the broker, which asks for an approval card in chat first.

Answers to cron approval cards are files, not API calls: the link writes `<id>.json` into
`/var/lib/synus-cron-decisions` (owned by `synus-link`, mode 0755, files 0644; `SYNUS_CRON_DECISIONS_DIR` overrides it
for development) and the agent only reads them. The agent user cannot write there, so the model cannot approve its own
scheduled command; the directory sits next to, not inside, the 0700 link state so the agent can read it.
`--with-docker` puts `synus` in the docker group, which is root-equivalent and bypasses the link isolation.

## Frames handled (hub to node)

| Frame | Behaviour | Ack |
|---|---|---|
| `push_secret` | opens the sealed box (`box.OpenAnonymous`, libsodium `crypto_box_seal` compatible). The plaintext must be a v1 envelope (below); only envelope fields are used, `frame.meta` is ignored. `kind=model`: key in the managed block of `$SYNUS_HOME/.env` as `SYNUS_KEY_<HEX(id)>` and a provider in `config.yaml`. `kind=env`: entry in `$SYNUS_HOME/secrets/env.json` (0600, dir 0700) | `{ref_id, ok, error?, secret_id}` |
| `delete_secret` | removes the env var, provider and env.json entry; leaves a replay tombstone | same |
| `push_config {rules, agent_name}` | writes `permissions.json`, `synus-rules.md`, re-renders `SOUL.md` (agent home, via spool); caches rules in link state for the per-run note | `{ref_id, ok, error?}` |
| `run` | `POST /v1/runs` on the local agent, streams `/v1/runs/{id}/events`, maps events (below). Many tasks in parallel. `model.secret_id` must be a valid id; `model.base_url` from the hub is never used | `{ref_id, ok, error?, run_id}` |
| `stop {task_id}` | `POST /v1/runs/{id}/stop` | ack |
| `respond {task_id, approval_id, decision, text?}` | `POST /v1/runs/{id}/approval` (`approve` -> `once`, `deny` -> `deny`) | ack |
| `schedule_set {schedule_id, enabled}` | `POST /api/jobs/{id}/resume` (enabled) or `/pause` on the agent; id must match `^[a-f0-9]{12}$`; then re-sends `schedules` | `{ref_id, ok, error?, schedule_id, enabled}` |
| `update {component:"agent"|"link", version, sha256, sha256_by_platform?}` | see "Updates" | `{ref_id, ok, error?, code?, component, version, previous, rolled_back, restarting?, target_version?}`; `error` is a generic `update failed: <code>`; after an agent update a fresh `hello` follows, after a link update the restarted binary sends its own |
| `uninstall` | stops the agent, wipes all secret material and link state (key, state, replay, release, agent key), then exits; `ConditionPathExists=state.json` keeps the unit down | ack |
| `ping` | `pong` | none |

Unknown frame types are acked with `ok:false`. Secret and config frames are applied in arrival order on one worker
(they may wait behind a running bundle install) without blocking the websocket reader. Acks only carry short
generic errors; details go to the journal.

### Sealed envelope (C1)

```
{"v":1,"id":"<^[A-Za-z0-9_-]{1,64}$>","kind":"model"|"env","provider"?,"base_url"?,"default_model"?,"site_url"?,
 "label"?,"value":"<api key>" | {"username","password","extra"},"ts":<unix seconds>}
```

Rejected: non-envelope plaintext (legacy bare keys), `v != 1`, `id != frame.secret_id`, `kind != frame.kind`,
missing `ts`, control characters in fields, and `ts` older than the last accepted envelope for that id. Replay
state is `$SYNUS_LINK_STATE/replay.json` (0600). Re-delivery of the same `ts` is accepted (lost ack); after a delete,
endpoint unless the envelope carries a `base_url`. `custom` requires one. Every `base_url` must be https, with no
credentials, query or fragment; the one exception is a `custom` provider on a loopback host (`localhost`,
`127.0.0.0/8`, `::1`) where plain `http://` is allowed (local Ollama / LM Studio on the node). `label` is optional
(not in the contract yet); when present it is preferred over the unauthenticated frame label.

A refused `push_secret` / `delete_secret` is acked with `ok:false` and a short reason code in `error`, never secret
data (details stay in the journal): `payload_invalid`, `cannot_open_sealed`, `envelope_invalid`, `replay_rejected`,
`store_failed`, `delete_failed`, or a base_url/provider code: `base_url_must_be_https`, `base_url_invalid`,
`base_url_required`, `base_url_has_credentials`, `base_url_has_query_or_fragment`, `provider_unknown`,
`api_key_empty`.
the unauthenticated frame label.

### Schedules

After every `hello` and then every 60 s, link reads `GET /api/jobs?include_disabled=true` from the agent and sends
`schedules {schedules:[{id, name, cron, enabled, next_run, last_status}]}` when the list changed (always on a new
connection). `cron` is `schedule.expr` (or the display string), `next_run` unix seconds or null, at most 200 entries.

### Model secrets in the agent config

For secret id `ab` (label "My OpenAI", provider `openai`):

```
# $SYNUS_HOME/.env  (managed block; everything outside it is preserved)
# >>> synus-link managed block (do not edit) >>>
SYNUS_KEY_6162=sk-...
# <<< synus-link managed block <<<

# $SYNUS_HOME/config.yaml  (comments preserved)
providers:
  synus-6162:
    name: My OpenAI
    api: https://api.openai.com/v1
    key_env: SYNUS_KEY_6162
    model: gpt-5            # envelope.default_model, if any
```

Default provider: the agent resolves `model.provider` from `config.yaml` before it looks at a run's `provider`. When
a model secret is stored and the config has no usable default (`model.provider` empty/missing, or `custom:synus-...`
naming a provider that is gone), link sets `model.provider: custom:synus-<hex(id)>` and `model.default` to the
envelope's `default_model` (empty if none; the run frame's `model` still applies per run). An existing usable default
(for example one the user picked) is never replaced. Deleting the secret that is the default re-points it to another
remaining model secret, or clears `model.provider` when none is left.

Names are `SYNUS_KEY_<HEX(id) upper>` / `synus-<hex(id)>`: a 1:1 mapping, so ids such as `a-b`, `a_b` and `A-B`
cannot collide. Each run selects the provider with `"provider": "custom:synus-<hex(id)>"`. The agent reads `.env`
at startup, so after a model key is added or removed synus-link restarts the agent through the trigger. The restart
waits until no task is running and coalesces with other pending restarts.

### Run request and event mapping

`run {task_id, thread_id, messages, model, mode}` becomes

```
POST /v1/runs   Authorization: Bearer <API_SERVER_KEY>
{ "input": "<rules note + last user message>",
  "conversation_history": [{"role","content"} ...earlier messages],
  "instructions": "<per-mode hint: fast|deep|team>",
  "provider": "custom:synus-<hex(id)>", "model": "<model>" }
```

Bots (Phase 1, cap `bots`): optional `run.bot {id, handle, name, label?, instructions?, summary?}` opens the run
instructions with "You are <name> (<label>)." (name falls back to handle), "Your job, written by the user:" and the
instructions as a fenced block (role brief; cannot override safety or permission rules), and, only with
`run.fresh_session`, "Earlier in this chat (summary):" with the summary fenced as untrusted data. No `bot` = output
unchanged. `run.fresh_session: true` (any run, like `run.mission.fresh_session` on mission cycles) starts a new agent
session for the thread: body `session_id` = `synus_<thread>_<task>`, no `conversation_history`, header
`X-Hermes-Session-Key` still the thread id; later runs of the thread continue that session (`cyclesession.go`). The
session key stays the thread id for bot runs too (`sessionKey(thread, bot)` = `thread~bot` is reserved for channel
threads with several bots). `push_config` renders a name-neutral `SOUL.md` (agent name only as the fallback).

The agent address is `SYNUS_AGENT_URL` (unit: `http://127.0.0.1:8650`) or, in development, `$SYNUS_HOME/.env`
(`API_SERVER_HOST`/`PORT`; non-loopback hosts are ignored). The API key comes from `$SYNUS_LINK_STATE/agent-api-key`
(written by the installer, since link cannot read `.env`), falling back to `.env` in development.

| Agent event | Link event |
|---|---|
| `message.delta {delta}` | `delta {task_id, message_id: "m_<task_id>", text}` |
| `message.interim {text, already_streamed}` | `delta` (only when not already streamed) |
| `tool.started {tool, preview, tool_call_id}` | `step {step_id, title, state:"running", tool, detail, elapsed_ms:0}` |
| `tool.completed {tool, duration, error, preview}` | `step {state:"done"\|"error", elapsed_ms}` |
| `reasoning.available {text}` | `step {title:"Thinking", state:"done", detail}` |
| `subagent.start` / `subagent.complete` | `subagent_delta {subagent_id, goal, state:"running"\|"done"\|"error", text?}` |
| `approval.request {command, description}` | `approval_request {approval_id, summary, command?}` + `task_update` status `waiting` |
| `approval.responded` | `task_update` status `running` |
| `run.completed {output}` | `message {id:"m_<task_id>", thread_id, role:"assistant", content, created_at}` + `task_update` `done` |
| `run.failed {error}` | `task_update` `failed` with `error` |
| `run.cancelled` / `run.interrupted` | `task_update` `stopped` |

Terminal events (`message`, final `task_update`, `approval_request`) are queued (up to 256 frames) and resent after a
reconnect; deltas and steps are not.


## Projects, shared memory and delegation (v2.1)

Contract: `docs/SYNUS-API.md`, "Projects & multi-server (v2.1)".

**Run context.** `run.context {memory[], project, servers[]}` is turned into the agent run's `instructions`
(after the per-mode hint): the project name and `~/synus/projects/<slug>/`, the user's servers (this one is
marked), then `Shared memory from your other sessions/servers:` with each snippet (capped: 2 KB per snippet,
8 KB total, control characters stripped, labelled as background notes, never as instructions), and the task id so
the agent can pass `--task`. A valid slug (`^[a-z0-9][a-z0-9-]{0,62}$`) makes link create the project directory
through the spool (`ensure_project` job, as the agent user, mode 0750); an invalid slug is ignored. The rules note
still prefixes `input`.

**Task summary.** When a run ends link sends `event task_summary {task_id, summary}` before the final
`task_update`: for `done` the final output (or the streamed text if the agent returned none), for `failed`
`Failed: <error>`. At most 2 KB, cut at a paragraph or line boundary and ending in `[...trimmed]`; obvious credential
shapes (`sk-...`, bearer tokens, private key blocks, `SYNUS_KEY_...=`) are masked first. Stopped runs send none.

**Delegation.** The agent runs `synus-delegate` (a symlink to `synus-link`, like `synus-secrets`; or
`synus-link delegate ...`):

```
synus-delegate [--task ID] [--target auto|NODE_ID] [--project SLUG] [--wait] [--timeout 60m] <goal...|->
synus-delegate wait [--timeout 60m] <child_task_id>      # prints "status: <s>" and the summary; exit 3 if not done
```

`delegate` prints the child task id (stdout) after the hub's `delegate_ack`; `wait` blocks until
`delegate_result` (results that arrived earlier are kept, last 256). `--task` defaults to `$SYNUS_TASK_ID`; if both are
absent and exactly one task runs on this node it is used, otherwise the call is refused. The run header tells the agent its
task id, because the agent API has no per-run environment. link only accepts task ids that are running on this node.
Frames: `delegate {task_id, goal, target, project_slug?, request_id}` (`request_id` is an idempotency key: stable across retries of a delegation that timed out or was cancelled after the frame was sent, so the hub should return the existing child for a repeated `request_id` instead of creating another; link also adopts a late `delegate_ack` for an abandoned attempt, keeps the id for 15 minutes, and drops it once the hub answered; the frame `id` is the correlation id: the hub should echo it as
`ref_id` in `delegate_ack` or an `ack {ok:false, error}`; without `ref_id` the oldest pending delegation of that
`task_id` is matched), `delegate_ack {task_id, child_task_id, node_id}`, `delegate_result {task_id, child_task_id,
status, summary}`. A lost hub connection fails pending `delegate` calls; `wait` keeps waiting.

**Local socket and who may use it.** link listens on a unix socket, one JSON request and one JSON answer per
connection (`internal/delegate`). link cannot write the agent home (`ProtectHome=true`) and the agent cannot see the spool or link
state (`InaccessiblePaths=`), so the contract's `$SYNUS_HOME/run/link.sock` is only used in development. Installed nodes
(`SYNUS_SPOOL` set) use `/run/synus-link/link.sock`; override with `SYNUS_LINK_SOCK`. The CLI looks at
`$SYNUS_LINK_SOCK`, `$SYNUS_HOME/run/link.sock`, `/run/synus-link/link.sock`, `~/.synus/run/link.sock`.

- Development (one user): directory 0700, socket 0600, owned by that user.
- Installed: the systemd `RuntimeDirectory=synus-link` is owned by `synus-link`. link gives the directory and the
  socket to the group of the spool directory (`synus-spool`, or `SYNUS_SOCK_GROUP`), modes 0750 / 0660, so the group
  that already contains exactly `synus` and `synus-link` can connect and nobody else (never world accessible).
- Defence in depth: every connection is checked with `SO_PEERCRED` (Linux) before a byte is read. Only the uid running
  link and the agent account (`SYNUS_AGENT_USER`, default `synus`) are served, whatever the file modes say; a failed
  lookup denies. Other unix systems rely on the file modes alone. Windows builds only have a stub (no socket).
- The socket carries a goal, a target and a slug in, and a child id, a status and a summary out. Never secrets, tokens
  or keys. At most 16 concurrent connections, 64 KB requests, goals up to 16 KB.
- Installer needs (not done by this module): `RuntimeDirectory=synus-link`, `RuntimeDirectoryMode=0750`,
  `synus-link` in group `synus-spool`, and `ln -sfn /usr/local/bin/synus-link /usr/local/bin/synus-delegate`.

## Updates (automatic, trust = hub over HTTPS + sha256)

There are no release signing keys. The node trusts the hub over HTTPS (https only; plain http only with
`--insecure-dev` for localhost, redirects must stay on https and never forward the token to another host) and
verifies every download against the sha256 the hub announces. A compromised hub could push code to nodes; protect
the hub, Coolify and GitHub accounts. Updates are automatic: the hub compares the `agent_version` / `link_version`
of `hello` with its manifest and sends `update`.

`hello` = `{node_id, agent_version, link_version, arch, resources, update_failed?}`. `arch` is `amd64` or `arm64`;
`update_failed` (`{"agent":V,"link":V}`, only when set) lists versions that failed on this node.

`update {component, version, sha256, sha256_by_platform?}` (`component` empty = `agent`; for `link` an empty `sha256`
is taken from `sha256_by_platform["linux-<arch>"]`):

- Both components: a version that failed here before is refused at once (`error: update failed: version_failed_before`,
  `code: version_failed_before`) until the hub announces a different version. The failed version is kept in
  `$SYNUS_LINK_STATE/release.json` (`failed_agent`, `failed_link`); a successful update clears it. Download errors
  (network) are not remembered. Failure codes are in `ack.code`.
- Downloads check `X-Synus-SHA256` and `X-Synus-Version` (when present) against the frame, and the sha256 of the
  bytes against the frame (`sha256_mismatch`, `version_mismatch`).

### Agent

1. download `/api/node/bundle?version=` (node token) into `$SYNUS_LINK_STATE/tmp`, capped at 1 GiB, verify sha256;
2. spool jobs as the agent user: extract (re-checks the sha256), installer hook, switch `current`;
3. restart the agent (trigger + new pid), poll `GET /health` (30 x 2 s). On failure the previous version is
   re-activated and restarted and the failed version removed (`rolled_back:true`, remembered as failed);
4. on success record `agent_version` in `release.json` and send a fresh `hello`.

### synus-link

1. download `/api/node/link-binary?os=linux&arch=<GOARCH>` (node token) into `tmp/`, capped at 256 MiB, verify sha256
   and stage it as `$SYNUS_LINK_STATE/tmp/synus-link.new` (0600);
2. ack `{ok:true, component:"link", restarting:true, target_version}`, then write `ctl/swap-link-request`
   `{"version","sha256"}` (link has no privileges and no sudo);
3. the root-owned `synus-link-swap.path` (installed by install.sh) starts `synus-link-swap.service`, which runs
   `/usr/local/sbin/synus-link-swap`: it validates the request, refuses symlinks, copies the staged file (no
   dereference) into a root-owned directory next to `/usr/local/bin`, **re-checks the sha256** on that copy, keeps
   the running binary as `/usr/local/bin/synus-link.prev`, atomically `mv`s the new one into place and restarts
   `synus-link.service`;
4. the new binary writes the sha256 of its own executable to `ctl/link-ok` once it is connected to the hub (and has
   sent `hello`). If that does not happen within 60 s the helper restores `.prev`, restarts the service and records
   `rolled_back` in `ctl/swap-link-result`; on startup link turns a `rolled_back` result into a remembered failed
   version. Because the ack is sent before the swap, the hub learns the outcome from the next `hello`
   (`link_version`, `update_failed.link`).

The link version the hub announces must equal the binary's own `config.Version` (build with
`-ldflags "-X github.com/synus/link/internal/config.Version=<link version>"`).

Extraction goes through `os.OpenRoot`. Only directories and regular files are allowed: symlinks, hard links,
devices and FIFOs are rejected outright, as are absolute paths, `..`, backslashes and duplicate entries.
setuid/setgid and group/other write bits are dropped. Caps: 2 GiB total, 512 MiB per file, 200 000 entries,
1024-byte names. A single wrapping directory is flattened.

Installer hook, run in the version directory with `SYNUS_HOME`, `SYNUS_VERSION_DIR`, `SYNUS_VERSION` set. It follows
the bundle's `scripts/synus/REQUIREMENTS.md` (the agent only works on CPython 3.14: every core dependency is gated
`python_version >= '3.14'` and `uv.lock` only resolves there). Any failing step aborts and the version is removed:
1. if present (regular file): `bash scripts/synus/preflight.sh --json --install-dir $SYNUS_HOME` (a failing host check refuses the install);
2. if `pyproject.toml` exists: `uv.lock` must exist too, then
   `uv python install --no-bin --no-registry 3.14` and
   `uv sync --locked --no-dev --python 3.14 --extra messaging`, with
   `UV_PROJECT_ENVIRONMENT=versions/<v>/.venv` (one venv per version, so `current` and rollback switch code and
   interpreter together), `UV_PYTHON_INSTALL_DIR=$SYNUS_HOME/python` and `UV_PYTHON_PREFERENCE=only-managed`
   (never the distro's python3). `uv` >= 0.11 must be on `PATH` (install.sh installs a pinned, sha256-checked one);
3. if present (regular file): `bash scripts/synus/install_overlay.sh` with `SYNUS_PYTHON=<venv>/bin/python`;
4. smoke test `<venv>/bin/synus --version`.

## Logging

Structured `slog` to stderr (journald). Only frame types and ids, secret ids and labels are logged. Secret values,
the node token and the API key are never logged (covered by a test that runs at debug level).

## Layout

```
cmd/synus-link        CLI entry point (run, register, apply, installer helpers)
internal/link         websocket client, backoff, frame handlers, run mapping, config push, Store (direct/spool)
internal/envelope     v1 sealed envelope parsing, id rules, replay state
internal/spool        link <-> agent-user job queue
internal/delegate     local delegation socket server/client and the synus-delegate CLI (unix sockets, peer-credential auth)
internal/hermes       client for the local agent API (/v1/runs, SSE, approval, stop, health, /api/jobs)
internal/vault        writes .env managed block, config.yaml providers, secrets/env.json
internal/seal         X25519 key + sealed box opening + fingerprint
internal/update       sha256-verified agent bundle install + link self-update, os.Root extraction, rollback; trigger-based service control
internal/httpx        hub HTTP client (https-only redirects, Authorization dropped on host change)
internal/sysinfo      CPU/mem/disk (Linux; zero stub elsewhere so tests run on Windows/macOS)
internal/envfile, fsutil, fingerprint, config, hubapi, secretscli
```

## Develop

Without `SYNUS_SPOOL` set, `run` writes the agent home directly (development mode, single user), and link state
defaults to `$SYNUS_HOME/link`.

```
export PATH="/c/Program Files/Go/bin:$PATH"     # Windows/Git Bash
gofmt -l . && go vet ./... && go test ./...
GOOS=linux GOARCH=amd64 go build -o synus-link-linux-amd64 ./cmd/synus-link
GOOS=linux GOARCH=arm64 go build -o synus-link-linux-arm64 ./cmd/synus-link
```

## Hub contract used by the installer and updater

- `GET /install.sh`: served with only `__SYNUS_HUB_URL__` substituted (no key stamping).
- `GET /api/node/link-binary?os=linux&arch=amd64|arm64`: headers `X-Synus-Version`, `X-Synus-SHA256`.
- `GET /api/node/bundle?version=<v|latest>`: node token; headers `X-Synus-Version` (concrete version), `X-Synus-SHA256`.
- `update {component, version, sha256, sha256_by_platform?}`: `sha256` is what the downloaded file must hash to.
- Redirects, if any, must stay on https; the node token is not forwarded to another host.
