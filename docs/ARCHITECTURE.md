# Synus architecture

Status: current as of 2026-11-11. Items marked **coming** are not built yet.

## In one minute

Synus is a web app plus a small hub. Each user connects one or more VPS servers. On each server we install two things:

- **synus-link**: a small program that keeps a secure connection to the hub.
- **synus-agent**: the AI agent (our fork of Hermes Agent). It does the work on that server.

The hub never runs an AI model. It never sees your model keys or website logins in plain text. The browser encrypts them, and only the target VPS can open them.

## Components

| Part | What it does | Where it runs | Code |
| --- | --- | --- | --- |
| Hub | Sign-up and login, chats, node registry, relay for commands and events, install script, bundle server | One container on the Coolify server | `engine-go/` (binary `synus-hub`) |
| Web app | Chat, onboarding, servers, settings | In the browser. The hub serves the files. | `web-panel/` (SvelteKit) |
| synus-link | Connects a VPS to the hub, writes keys, passes runs to the agent, handles updates | User's VPS, systemd service `synus-link` | `link/` (Go) |
| synus-agent | The AI agent: runs tasks, tools, approvals, schedules | User's VPS, systemd service `synus-agent`, API on `127.0.0.1:8650` | `agent/` (Python, git subtree of Hermes Agent) |
| Installer | Sets up a VPS in one run: user, dependencies, both services, sudo rules | Served by the hub at `/install.sh` | `deploy/node/install.sh`, `uninstall.sh` |
| Landing page | Static marketing page | Static hosting | `landing/` |
| Android app | Frozen. Not built. | Not used | `archive/` |

## Big picture

```
   Browser (web app)
        |
        |  HTTPS   REST             /api/*
        |  WSS     live events      /api/sync
        v
+------------------------------------------------+
|  Synus hub  (one Go binary, one container)     |
|                                                |
|  REST API         live sync (with replay)      |
|  node link hub    installer + bundle server    |
|                                                |
|  SQLite: control.db + vaults/<user_id>.db      |
+------------------------------------------------+
        ^                               ^
        | WSS, opened BY the VPS        | SSH, only during setup,
        | node token, no open ports     | hub connects to VPS
        |                               | (host key pinned)
        |                               |
+------------------------------------------------+
|  User VPS (Ubuntu 22.04 / 24.04)               |
|                                                |
|  synus-link (Go) --HTTP 127.0.0.1:8650-->      |
|                       synus-agent (Python)     |
|                                                |
|  ~/.synus: link key, .env, config, skills      |
+------------------------------------------------+
        |
        |  HTTPS, outbound only, user's own API key
        v
  Model provider (OpenAI, Anthropic, OpenRouter, ...)
```

Key point: the model calls go from the VPS straight to the provider. The hub is not in that path.

## Data flows

### 1. Sign up

1. The browser sends `POST /api/register` with email, password and name.
2. The hub hashes the password with bcrypt and saves the user in `control.db`.
3. The hub returns a session token and sets the `synus_session` cookie.
4. The browser opens onboarding.

### 2. Save a model key or a website login (sealed secrets)

1. The browser gets the node list, which includes each node's public key.
2. The browser encrypts the secret with libsodium `crypto_box_seal`, once for each target node.
3. The browser sends only ciphertext and labels: `POST /api/secrets`.
4. The hub stores the ciphertext per node (state `pending`) and sends `push_secret` over the node link.
5. synus-link opens the box with its private key. It writes a model key to `~/.synus/.env` or a website login to `~/.synus/secrets/env.json`. Then it acknowledges.
6. The hub marks the node `acked` and deletes the ciphertext.

The hub keeps ciphertext only until the node confirms. It never holds a plain-text value.

**Not built yet:** the browser trusts the node public key that the hub reports. Node key pinning and the sealed envelope (which binds each secret to its id, kind and time) are specified in SYNUS-API.md. Until they ship, a compromised hub could receive secrets. See SECURITY.md section 2.

### 3. Connect a VPS

There are two ways. Both end the same way.

**A. The hub connects over SSH (one time).**

1. The user enters host, port, user, and a password or key: `POST /api/nodes`.
2. The hub checks the address against the deny-list (see SECURITY.md). It connects, reads the server's host key, and shows the SHA256 fingerprint. The node status is `pending_host_confirm`.
3. The user compares the fingerprint with the server's fingerprint and confirms: `POST /api/nodes/{id}/confirm-host`.
4. The hub pins that host key, uploads the installer, and runs it. The installer creates the `synus` user, installs dependencies, downloads synus-link and the agent bundle (checksums checked), and starts both services.
5. The SSH credentials are dropped when setup ends. If the user never confirms, they are dropped after 10 minutes. They are never written to disk or the database.

**B. The user pastes one command (no SSH access given to Synus).**

1. `POST /api/nodes/join-token` returns a one-line command.
2. The user runs it as root on the VPS: `curl -fsSL https://<hub>/install.sh | sudo bash -s -- <join_token>`.
3. The join token is valid for 30 minutes and works once.

After install, synus-link registers with the hub. The hub returns a node ID and a node token. The hub stores only a hash of the node token.

### 4. Chat and tasks

1. The browser sends a message: `POST /api/threads/{id}/messages`, with the chosen VPS and model.
2. The hub saves the message in the user's vault and creates a task.
3. The hub sends a `run` frame to the VPS over the node link.
4. synus-link calls the local agent (`POST /v1/runs` on 127.0.0.1) and reads the agent's event stream.
5. Each agent event becomes a frame back to the hub: text, steps, sub-agent output, approval requests, and the final message.
6. The hub stores each event with a sequence number (`seq_id`) and pushes it to the browser over `/api/sync`.
7. If the browser disconnects, it reconnects with the last `seq_id` it has. The hub replays what it missed, then streams live.

### 5. Approvals and stop

- The agent asks for approval. The hub gets an `approval_request` event and shows an approval card in the browser.
- The user answers: `POST /api/tasks/{id}/respond` with `approve` or `deny`. The link passes it to the agent.
- To stop a task: `POST /api/tasks/{id}/stop`. The link tells the agent to stop the run.

### 6. Agent updates

1. A push to `main` makes Coolify rebuild the hub image. The image builds the agent bundle and the synus-link binaries, and writes their manifest (`/app/releases/manifest.json`).
2. When a server connects (`hello`), or the hub starts with a new version, the hub compares the server's agent and synus-link versions with the manifest. If they differ, it sends `update {component, version, sha256}`. An operator can also start one with `POST /api/nodes/{id}/update`. At most 5 servers update at once.
3. synus-link downloads the file with its node token and checks the sha256 against the value the hub sent. The hub chose that value, so this is an integrity check, not proof of origin.
4. The agent is unpacked into `~/.synus/versions/<version>`, the `current` link is switched, and the agent restarts. synus-link writes its new binary to its state folder and asks a root-owned systemd path unit to swap `/usr/local/bin/synus-link` and restart.
5. The agent is checked on `/health` (up to 30 tries, 2 seconds apart).
6. If any step fails, the previous version is restored and the node reports `rolled_back: true`.

There is no release signing. The hub is the update source (see [SECURITY.md](SECURITY.md) section 2). **Not built:** a canary rollout. Every push reaches every connected server.

### 7. Live sync and replay

Every chat change is an event with a `seq_id` that only goes up. The browser keeps the last `seq_id` it has (in IndexedDB, through Dexie). On connect it sends that number. The hub replays newer events and then streams live ones. The browser never misses an event and never sees one twice.

## Projects, auto server choice, memory and delegation (v2.1)

A **project** is a folder of work on one server, at `~/synus/projects/<slug>/`. A project lives on one server at a time, so two servers never edit the same files. Memory is not split by server: the hub keeps it for the whole account.

- **Projects.** A project is pinned to a server, or set to Auto. With Auto, the hub picks a server when the first task starts and pins the project to it. Chats without a project are quick chats.
- **Auto server choice.** For Auto and quick chats, the hub picks the least loaded online server that has a usable model key and is healthy (enough disk and memory). If none fits, the request fails with `no_server_available`.
- **Project lock.** One running task per project, across all servers. Other tasks wait in a queue.
- **Unified memory.** The hub indexes every chat message and every task summary. Each run gets the most relevant pieces (about 6 KB), so any server can continue with the same context. Each node sends a summary when a task ends.
- **Delegation.** A running agent can hand a sub-task to another of your servers. The hub creates a child task there and sends the result back to the parent's server when the child finishes. Delegation never moves a project.

```
 Browser
    |  REST: projects, chats, node_id = auto | <id>
    v
+--------------------------- Hub ----------------------------+
|  orch:  choose server -> take project lock -> build run    |
|         run.context = memory + project + server list      |
|  memory index:  messages + task summaries (all servers)    |
|  delegation:    child task (parent_task_id) on chosen node |
+------------------------------------------------------------+
    |  run {context}               ^  event task_summary
    |  delegate_result             |  delegate {goal, target}
    v                              |  (agent runs synus-delegate)
 Server A (synus-link + agent) <---+--->  Server B (synus-link + agent)
    project files: ~/synus/projects/<slug>/   (only on the pinned server)
```

The flow for a delegated task:

1. The agent on server A runs `synus-delegate "<goal>"`. It talks to synus-link over a local socket.
2. synus-link sends `delegate` to the hub. The hub checks the parent task, then creates the child task on the chosen server.
3. The hub answers with `delegate_ack` (or a refusal, see SYNUS-API.md) and starts the child.
4. When the child finishes, the hub sends `delegate_result` to server A, with the child's summary.

Details, refusal codes and the socket paths are in [SYNUS-API.md](SYNUS-API.md) ("Projects & multi-server (v2.1)") and [link/README.md](../link/README.md).

## Storage

### Hub today (SQLite)

Files live in `SYNUS_DATA_DIR` (default `/data`, which is a Coolify volume).

| File | Holds |
| --- | --- |
| `control.db` | users, agent profiles, nodes (node token hashes), join tokens, secrets (metadata only), secret_nodes (ciphertext only while pending), tasks, schedules, rules |
| `vaults/<user_id>.db` | threads, messages, sync_events (the event log), chunks (text for search) |

Only one hub process should run at a time. SQLite allows one writer.

### On the user's VPS

Everything lives under `/home/synus/.synus`, owned by the `synus` user.

| Path | What | Mode |
| --- | --- | --- |
| `link/key` | X25519 private key. Never leaves the VPS. | 0600 |
| `link/state.json` | hub URL, node ID, node token | 0600 |
| `.env` | agent API key and model keys (managed block) | 0600 |
| `config.yaml` | providers, approval mode, skill folders | |
| `SOUL.md`, `SYNUS.md` | persona and capability guide | |
| `permissions.json`, `synus-rules.md` | the user's rules | |
| `secrets/env.json` | website logins (env vault) | 0600 |
| `overlay/` | skills and workflows | |
| `versions/<version>/`, `current` | installed agent versions | |

The agent works in `/home/synus/synus`, with `projects/`, `logs/` and `bin/` inside.

Today both synus-link and synus-agent run as the `synus` user. A separate `synus-link` user is specified but not built. See SECURITY.md section 5.

### Coming: Postgres, Valkey, River (currently SQLite)

The plan is to move the hub to:

- **Postgres 17 with pgvector** for users, threads, messages, events, nodes, secrets, tasks and memory chunks.
- **Valkey** for live fan-out between hub instances and for rate limits.
- **River** for background jobs such as installs and health checks.

Status: the SQL migrations exist in `engine-go/internal/store/pg/migrations/` (001 to 004). The Go Postgres store is a stub (`pg/doc.go`). `go.mod` has no Postgres driver. Nothing connects to Postgres or Valkey yet. Local development and tests use SQLite only.

## Ports

| Where | Port | Used by | Reachable from |
| --- | --- | --- | --- |
| Hub container | 8642 (`SYNUS_ADDR`) | Coolify proxy | Only through the proxy (public HTTPS on 443) |
| Dev web app | 5173 | Browser | Your PC only |
| Dev hub | 8642 | Web app dev proxy | Your PC only |
| Agent API on VPS | 127.0.0.1:8650 | synus-link | Loopback only, never public |
| VPS to hub | outbound 443 | synus-link | Outbound only. No inbound ports on the VPS. |
| Hub to VPS (setup) | 22, or 1024 to 65535 | Installer over SSH | Outbound from the hub, setup only |
| Postgres, Valkey (coming) | 5432, 6379 | Hub | Internal network only |

## Design choices

| Choice | Why | Revisit when |
| --- | --- | --- |
| One Go binary for the hub | Cheap, easy to run and deploy | You need more than one hub instance (then Postgres and Valkey) |
| SQLite for now | No database server to run | Multiple hub instances or heavy write load |
| Agent runs on the user's VPS | Keys stay with the user. Hub has no model costs. | Never, this is the product design |
| synus-link opens the connection | No open ports on the user's VPS | Never |
| Fork Hermes Agent (MIT) | Keep upstream fixes, rebrand the rest | Upstream changes break our overlay too often |
| Sealed secrets | The hub cannot read keys or logins | Users ask for server-side key use (against the design) |

## The agent (`agent/`)

- Based on Hermes Agent v0.23.1 (MIT, Nous Research). Versions look like `v0.23.1-synus.N`.
- The bundle ships the upstream `LICENSE` and our `NOTICE`. The build script checks that `LICENSE` is unchanged.
- The command is `synus`. The state folder is `~/.synus` (set through `SYNUS_HOME` and `HERMES_HOME`).
- Persona, skills and the capability guide live in `agent/overlay/`. An install script copies them into place.
- Brand changes live in `agent/synus_brand.py`. Python package names stay the same so upstream merges still work.
- The code lives in `agent/` as a squashed git subtree. Taking a new upstream release: [AGENT-UPDATES.md](AGENT-UPDATES.md).
- Tests for brand leaks and persona live in `agent/tests/synus/`. CI runs them.
- **Coming:** a weekly job that opens a PR when a new upstream release appears.
