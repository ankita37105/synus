# Synus security

Status: checked against the code on 2026-11-13. Each control is tagged:

- **Built**: in the code on `main` now. The file is named.
- **Partly built**: the main part is in the code. The text says what is missing.
- **Not built**: a decision or a plan that is not in the code yet.
- **Gap**: a known weakness with no fix in progress.
- **Deferred**: the owner decided not to build it now.

Report vulnerabilities privately through GitHub Security Advisories (see the root `SECURITY.md`). Do not open a public issue.

## 1. Honest limits (read this first)

1. **Users are root on their own VPS.** A user, or anyone with root there, can read everything installed: the agent code, its config and the files that hold keys. We rebrand names, paths, services and the UI. We do not hide or obfuscate the code.
2. **The hub serves the web app.** The web JavaScript comes from the hub. A hub that changes it could read what a user types before it is sealed. There is no signed or pinned web build. Residual risk.
3. **The hub is the update source.** Servers take agent and synus-link updates from the hub over HTTPS and check only the sha256 the hub announces. Release signing is optional and off by default (see [RELEASE-SIGNING.md](RELEASE-SIGNING.md)); without a configured public key, a compromised hub, Coolify account or GitHub account can push code to every server. Protect those accounts with two-factor login.
4. **Keys used on Synus cloud live on the hub.** A model key set to **Use on Synus** is stored on the hub, encrypted with the hub master key. The hub decrypts it in memory for each call. This is a different trust model from **Locked to my server** keys (section 2).
5. **The agent is a fork of Hermes Agent (MIT).** The upstream `LICENSE` stays in the install folder, and our `NOTICE` ships with it. The bundle build fails if `LICENSE` changes. We do not use Nous or Hermes trademarks.
6. **SSH passwords are used once, in memory.** They are dropped after setup. Give Synus a dedicated password or key and rotate it after setup. The one-line command gives Synus no SSH access at all.
7. **Prompt injection cannot be fully fixed.** The agent reads web pages, files and emails. Those can carry instructions meant to hijack it. Approvals and hard blocks limit the damage. They do not stop it.

## 2. Where each kind of key lives

| Key type | Where the plain value exists | What the hub stores | Who can use it |
| --- | --- | --- | --- |
| Model key, **Use on Synus** | Hub memory, during a call | AES-256-GCM blob, data key wrapped by a key derived from `SYNUS_MASTER_KEY` (`engine-go/internal/hubkeys/crypto.go`). The blob is bound to `user_id|secret_id`. | Synus cloud chats, and VPS runs through the hub model proxy (section 4.13). |
| Model key, **Locked to my server** | The VPS only, in the agent's `.env` | Ciphertext sealed in the browser, only until the server confirms it | Runs on that one server |
| Website login (env vault) | The VPS only, `~/.synus/secrets/env.json` | Ciphertext only until confirmed | The agent on that server, through `synus-secrets run` |
| Connector tokens (Gmail, GitHub and others) | Hub memory, during a call | AES-256-GCM blob under a separate key derived from the master key (`engine-go/internal/connectors/crypto.go`) | Synus cloud and the user's servers through the hub |
| Telegram or Discord bot token | The VPS only, in the agent's `.env` | Ciphertext only until confirmed | The agent's chat gateway on that server, switched on from the server page (section 4.18). |

**What "zero knowledge" covers.** For keys **Locked to my server** and website logins, the hub cannot read the value from its stored data:

- A stolen hub database or backup holds only ciphertext, and the ciphertext is deleted once the server confirms it (`AckSecret`, `engine-go/internal/store/secrets.go` and `store/pg/secrets.go`).
- `GET /api/secrets` never returns ciphertext or key values.
- Install output is redacted.

It does not cover keys set to **Use on Synus** or connector tokens. Those are encrypted at rest, but the hub holds the master key, so a hub operator with the environment and the database can decrypt them.

**What a fully compromised hub can still do** (to locked keys too):

- **Serve modified web JavaScript** that seals to a key the attacker picked, or sends secrets elsewhere. No fix built.
- **Send run, approval and update frames.** The hub can ask the agent to do anything in its power, including approving its own approval cards. Device-signed frames are **Deferred** (owner decision, 2026-11-12).
- **Ship a malicious agent or synus-link.** Accepted trade-off. See limit 3.
- **See SSH setup credentials** during the up to 10 minutes it holds them.
- **Read chats.** Chat text, agent events and uploaded files are stored in plain text.

What it can no longer do:

- **Substitute the node public key without notice.** **Built.** The user confirms a server's key fingerprint once. The browser pins `{node_id: pubkey}` in localStorage and refuses to seal, with a warning, if the hub later reports a different key (`web-panel/src/lib/crypto/seal.ts`, `web-panel/src/lib/state/pins.svelte.ts`). The fingerprint is computed in the browser, never taken from the hub. Limit: the pin lives in that browser. A new browser trusts on first use again, so confirm the fingerprint against `synus fingerprint` or `sudo synus-link pubkey --fingerprint` on the server.
- **Swap or replay sealed blobs.** **Built.** The browser seals an envelope v1 `{v, id, kind, provider…, ts, value}`. The node checks that `id` and `kind` match the frame, takes every security field from the envelope rather than the frame, and refuses an envelope older than the last one it accepted for that id. Deletes leave a tombstone, so a deleted secret cannot be re-sent (`link/internal/envelope/envelope.go`, `replay.go`).

**Bottom line:** do not describe Synus as "nobody can see your keys". Say: keys locked to your server are never stored readable on the hub; keys used on Synus cloud are stored encrypted on the hub and used there.

## 3. What we protect, and from whom

| Asset | Where it lives | If it leaks |
| --- | --- | --- |
| Model API keys | See section 2 | Someone spends the user's money |
| Website logins | VPS `~/.synus/secrets/env.json` | Account takeover on those sites |
| Connector tokens | Hub, encrypted | Access to the user's mail, files, repos |
| SSH setup credential | Hub memory, up to 10 minutes | Root on the user's VPS |
| Node private key | VPS `/var/lib/synus-link/key` (0600, owner `synus-link`) | Decrypts future secrets sent to that node |
| Node token | VPS `/var/lib/synus-link/state.json` (0600). The hub stores only a hash. | Impersonate the VPS to the hub |
| Session token | Browser cookie | Act as the user until the session is deleted or expires |
| Chats, events, files | Hub database (Postgres, or SQLite in `/data`) | Private conversations |
| `SYNUS_TOKEN_SECRET`, `SYNUS_MASTER_KEY` | Coolify environment | Forge sessions; decrypt hub-stored keys and connector tokens |

**Who might attack:** an anonymous internet visitor; a registered user trying to reach another user's data; a web page, file or email the agent reads (prompt injection); a model that produces bad output; an operator mistake (leaked environment, wrong volume).

**Trust boundaries:** browser to hub (HTTPS). Hub to VPS (WSS with a node token; SSH during setup). synus-link to agent (loopback only). Agent to the internet. Hub to model providers and connector APIs (Synus cloud).

## 4. Controls

### 4.1 Sealed secrets

- **Built.** The browser encrypts each locked secret with libsodium `crypto_box_seal` to the target node's X25519 public key (`web-panel/src/lib/crypto/seal.ts`). One ciphertext per node.
- **Built.** Envelope v1, fingerprint pinning and replay checks (section 2).
- **Built.** synus-link opens the box with its private key and logs only the secret id and label (`link/README.md`, covered by a debug-level test).
- **Limit.** A secret sent to node A cannot be read on node B. A new server needs its locked secrets entered again.
- **Limit.** The hub sees labels and metadata (provider, base URL, site URL, notes).

### 4.2 Hub-stored keys and connector tokens

- **Built.** Envelope encryption: a random data key per record, AES-256-GCM, wrapped by a key derived from `SYNUS_MASTER_KEY` with HKDF-SHA256. Model keys and connector tokens use different derived keys (`hubkeys/crypto.go`, `connectors/crypto.go`).
- **Built.** The additional data binds each blob to its user and secret id, so a blob moved to another row fails to decrypt.
- **Built.** Plain values exist only in memory for one request. Model lists cached per key are scoped to the owner (`hubkeys_test.go`).
- **Built.** If `SYNUS_MASTER_KEY` is unset, it is derived from `SYNUS_TOKEN_SECRET` (`engine-go/cmd/synus-hub/wire.go`). Either secret must decode to at least 32 bytes or the hub refuses to start.
- **Limit.** Changing the master key (or, when it is derived, the token secret) makes every hub-stored key and connector token unreadable. Users must enter them again.

### 4.3 SSH setup credentials

- **Built.** Used once, held in memory only, for at most 10 minutes before the user confirms (`CredTTL`, `engine-go/internal/provision/provision.go`). Wiped after use. Never written to disk, the database or sync events.
- **Built.** Install output is redacted before the user sees it: passwords, tokens, PEM keys, bearer tokens and long random strings become `[redacted]`. Lines are capped at 400 characters (`provision/redact.go`).
- **Built.** A key login can come with a separate sudo password. A wrong sudo password fails clearly (`sudo_password_rejected`), checked in a session of its own so the join token never reaches sudo's prompt. SSH keepalives run during the install. A server that asks for a one-time code is refused with a clear message (`provision/job.go`, `sshconn.go`).
- **Built.** The install runs under a hub-side timeout (`SYNUS_INSTALL_TIMEOUT`, default 45 minutes), reported as `install_timeout`. A server whose installer stops reporting for 25 minutes (for example after a hub restart) is marked failed with that reason instead of staying "installing".

### 4.4 Host key pinning (SSH setup)

- **Built.** The hub reads the server's host key first and shows its SHA256 fingerprint. Setup runs only if the user confirmed that fingerprint (`ErrFingerprintMismatch`). The session then accepts only that exact key (`ssh.FixedHostKey`).
- **Built.** The key type is shown with the fingerprint, with the matching `ssh-keygen` command (`provision/provision.go`). A host key that differs from the confirmed one stops the install (`host_key_changed`).

### 4.5 Address checks (SSRF)

- **Built, setup path** (`engine-go/internal/provision/hostcheck.go`): refuses loopback, private, link-local (including 169.254.169.254), multicast, reserved and unspecified addresses; refuses `localhost`, `*.localhost`, `*.internal`, `*.local`, `*.localdomain`, `*.home.arpa`, `*.lan` before DNS; refuses a name if any address it resolves to is blocked; connects to the checked IP, not the name; allows only port 22 and 1024 to 65535.
- **Built, Synus cloud tools.** `fetch_url` and file downloads go through an SSRF guard (`engine-go/internal/tools/ssrf.go`). MCP and OAuth connector calls use their own guard that also blocks special-purpose ranges (`connectors/netguard.go`). Custom model base URLs for hub-stored keys get the strict check (`httpapi/secrets.go`).
- **Built.** `SYNUS_ALLOW_PRIVATE_HOSTS=1` turns these checks off. Development only.
- **Limit.** The agent's own browsing on a VPS runs on the VPS and is not covered.

### 4.6 Tokens

- **Built.** Node tokens and join tokens are stored as SHA-256 hashes.
- **Built.** Join token: valid 30 minutes, works once (`joinTokenTTL`, `httpapi/nodes.go`).
- **Built.** Node token: sent only in the `Authorization: Bearer` header.
- **Built.** Per-IP rate limits on node registration (30 per 10 minutes) and bundle downloads (60 per 10 minutes); node creation is limited per user and IP.
- **Built (installer side).** The installer reports its phase and, on failure, a code, a message and a redacted log tail to `POST /api/node/install-report`, authenticated by the join token or the node token (`deploy/node/install.sh`).
- **Built.** The hub side of that route is rate limited per IP, keeps the log tail capped at 16 KiB and shows it on the server card. `POST /api/nodes/{id}/join-token`, `/retry-install` and `/repair` re-run the install over SSH with the host key the user confirmed, or issue a fresh join token for a server stuck before it registered.
- **Built.** The one-command install adds `sudo` only when the user is not root, and carries the install options the user ticked. The token travels in the environment, never in the arguments.

### 4.7 Passwords and sessions

- **Built.** Passwords use bcrypt (default cost), minimum 8 characters (`httpapi/auth.go`, `handlers.go`).
- **Built.** Session tokens are HMAC-SHA256 signed, valid 30 days, and bound to a server-side session row. Logging out deletes the row, which revokes the token. Session lookups are cached for 10 seconds, so a revoke can take up to 10 seconds to apply (`sessions.go`, `sessioncache.go`).
- **Built.** Cookie `synus_session`: HttpOnly, Secure, SameSite=Lax.
- **Built.** Login: 10 attempts per 15 minutes per IP and per account. With Valkey configured the counters are shared and survive restarts; without it they live in memory and reset on restart (`cmd/synus-hub/limiter.go`).
- **Gap.** Account sign-up (`POST /api/register`) has an origin check but no rate limit.
- **Built.** The first account becomes the admin.

### 4.8 CSRF and WebSocket origin

- **Built.** Cookie-authenticated writes must send `Content-Type: application/json`, and a present `Origin` must match the host (`csrfSafe`, `httpapi/api.go`).
- **Built.** The sync WebSocket uses the library's default same-origin check (`engine-go/internal/sync/serve.go`).

### 4.9 Tenant isolation

- **Built.** The user id comes from the verified token only. Hub queries are scoped to it. Node acknowledgements check that the user owns both the secret and the node.
- **Built.** With SQLite, each user's chats are in their own file (`vaults/<user_id>.db`), with a path-traversal test. Data folders are created 0700 (`store/store.go`). With Postgres, rows are scoped by user id in every query (`store/pg`).
- **Limit.** All users share one hub process, and this is isolation by code, not encryption. The operator can read all data.
- **Built.** Cross-server delegation only targets the same user's servers.
- **Built at the hub; no panel switch yet.** Each server has an accept-delegations setting (`PATCH /api/nodes/{id}`, `accept_delegations`). When it is off, the hub refuses tasks that the user's other servers hand to it (`delegation_refused`), so one compromised server cannot hand work to another. **Not built:** the switch on the server page.

### 4.10 Synus cloud (agent on the hub)

- **Built.** The cloud agent runs a tool loop in the hub process with web search, URL fetch, file read and create, images, slides, audio transcription, skills and connectors (`engine-go/internal/cloudagent`, `engine-go/internal/tools`). It has no shell and no file system access beyond the user's own files.
- **Built.** Untrusted PDF and XLSX files are parsed in a short-lived child process with memory, CPU, file size, output and time limits, and no hub secrets in its environment. There is no fallback to parsing in the hub process (`tools/sandbox.go`, `sandbox_linux.go`).
- **Built.** Connector actions that change things follow the user's permission rules and ask first where the rules say so (see [help/connectors.md](help/connectors.md)).

### 4.11 Agent API on the VPS

- **Built.** The agent API listens on `127.0.0.1:8650` only. The installer refuses to finish if `API_SERVER_HOST` is not `127.0.0.1`. A random 32-byte `API_SERVER_KEY` is created per install and kept in the agent's `.env` (0600). The agent dashboard is not started.
- **Partly built.** Anything running as `synus` (that is, the agent's own shell) can still read `.env`, including locked model keys and the API key. The terminal deny list now blocks the common ways to read it: `*.synus/.env*`, `*synus_home*/.env*`, `*hermes_home*/.env*`, `*/proc/*/environ*`, `*api_server_key*` and bot-token patterns. It is a list of patterns, not a sandbox (best effort, see 4.12).

### 4.12 Approvals and rules

- **Built.** Approval mode `smart` is the default: a reviewer model approves routine commands and escalates risky ones. `manual` asks for every dangerous command. `off` keeps only the hard blocks (`agent/overlay/config/config.yaml.tmpl`).
- **Built.** A short hard-block list applies in every mode (for example `rm -rf /`, `mkfs`, reading `.synus/secrets` from the terminal). These are glob patterns, best effort.
- **Built.** The user's rules (`auto`, `when_told`, `ask_first`, `hand_off`) are written to `permissions.json` and `synus-rules.md` and added to every run. They are guidance the model reads, not enforced by code.
- **Built.** Approval cards offer the choices the agent sends: **Once**, **This session**, **Always** and **Deny**. A card nobody answers is denied after the configured wait (`approvals.timeout`: 600 seconds by default on new installs; the panel can change it). Scheduled jobs queue their approval cards into the server's **Scheduled** chat by default (`approvals.cron_mode: queue_to_chat`, waiting up to 3600 seconds), or deny them (`deny`). The agent can ask a clarifying question, and the typed answer reaches it.
- **Not built.** Turning off "always allow" per server: the panel saves `approvals.allow_always`, but the agent does not read it yet, so **Always** is still offered. A typed reason on **Deny** is accepted by the hub but not passed to the agent.

### 4.13 Model access for VPS runs (hub model proxy)

**Built.** Owner decision, 2026-11-12. The hub serves OpenAI- and Anthropic-compatible endpoints (`/api/node/llm/openai/v1/{models,chat/completions,responses}` and `/api/node/llm/anthropic/v1/messages`, `httpapi/node_llm.go`). A server can run on hub-stored keys when its link announces the `hub_llm` capability. What it does:

- A server can use the user's **Use on Synus** keys without the key ever being copied to the server. The link writes a `synus-hub` provider whose base URL is `<hub>/api/node/llm/openai/v1` or `<hub>/api/node/llm/anthropic`. The agent calls it with the node token. The hub checks that the node belongs to the user who owns the key, decrypts the key in memory and forwards the call.
- A fresh server with only hub-stored keys works with no extra setup.
- **Locked to my server** keys keep working as before: they go straight from the server to the provider.
- **Trade-off.** Proxied calls pass through the hub, so prompts and replies of those runs are visible to the hub, as they are for Synus cloud. A user who wants model traffic to bypass the hub uses a locked key.
- **Limit.** A stolen node token can spend that user's hub-stored keys through the proxy until the server is removed.

### 4.14 Logging and redaction

- **Built.** synus-link logs frame types, ids and labels only, covered by a test.
- **Built.** Provisioning output is redacted (4.3).
- **Built.** The installer writes `/var/log/synus-install.log` (root only) and redacts what it reports to the hub (`deploy/node/install.sh`).
- **Built.** Diagnostics (service logs, preflight, versions, disk and memory) are redacted on the server and capped at 256 KiB per request before they reach the panel.
- **Limit.** Chat text is stored in plain text. Do not paste secrets into chat. Use the private forms.

### 4.15 Updates and supply chain

- **Built.** Every download is checked against the sha256 the hub announced. Unsafe tar paths are refused. Version strings must match `^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`. A bundle with `pyproject.toml` but no `uv.lock` is refused.
- **Built.** A failed update rolls back to the previous version and reports `rolled_back`. A node does not retry a version that failed. At most 5 servers update at once (`engine-go/internal/updates/scheduler.go`).
- **Built.** `uv` is pinned by version and sha256 in `install.sh`. Python comes through uv (checksums checked by uv). The agent installs with `uv sync --locked`.
- **Built.** The VPS never needs GitHub credentials.
- **Built.** Agent and synus-link versions come from content hashes of `agent/` and `link/`, so a web-only or hub-only change does not update servers (`Dockerfile`). The hub archives each release it serves and keeps the last 3 (`updates/history.go`). synus-link refuses to swap itself or the agent during a run and answers `busy` (`link/internal/link/handlers.go`), and the hub scheduler can defer updates to a busy node (`updates/scheduler.go`).
- **Built.** The hub tells the update scheduler which servers are busy (running, waiting or dispatched tasks), and their updates wait; the scheduler rechecks every 30 seconds. Admins can roll back to the previous release, or pin an older one, through the release admin routes (`/api/admin/releases*`, see SYNUS-API.md). There is no panel control for them yet.
- **Not built.** A per-user switch to turn automatic updates off. Updates are on for every server.
- **Gap.** No canary rollout. Each release reaches every connected server.

### 4.16 Prompt injection

- **Built.** Approvals, hard blocks, least privilege on the VPS (section 5), and the rules in `SYNUS.md`: never print secrets, and ask before sending messages or publishing.
- **Limit.** A model can still be fooled into a step the user approves. There is no complete fix.

### 4.17 Website logins used by the agent

- **Built.** The agent uses a login through `synus-secrets run <label> -- <command>`. The values go into that command's environment, so the agent does not need to print them.
- **Limit.** Any command can print its own environment. Only store logins for sites you are happy to automate.

### 4.18 Chat gateways on the server (Telegram, Discord)

- **Gap, for hand-made setups.** A bot token that someone adds to the agent's `.env` by hand is not managed by Synus, so that platform would be a second command channel outside the panel.
- **Built.** Gateway platforms are off unless switched on from the server page. The user pastes the bot token there; it is sealed to the server like any locked secret (`platform_token` kind, allowed names `TELEGRAM_BOT_TOKEN`, `DISCORD_BOT_TOKEN`, `SLACK_BOT_TOKEN`, `SLACK_APP_TOKEN` only). The agent starts a platform only when it is on the gateway allowlist, and the panel shows each platform's status. Telegram and Discord have an on/off switch in the panel.

## 5. Privileges on the VPS

From `deploy/node/install.sh` on `main`:

- **Built.** Three accounts. `synus` runs the agent and owns `/home/synus`. `synus-link` runs the link daemon and owns `/var/lib/synus-link` (0700: node key, node token, replay state). `synus-spool` is a shared group; `/var/spool/synus` is the only hand-off between them. The agent cannot see the link's state directory (`InaccessiblePaths=`).
- **Built.** The link restarts or stops the agent through trigger files watched by root-owned systemd `.path` units, each running one fixed `systemctl` command. The link updates itself through `synus-link-swap.path`.
- **Built.** No sudo for either account by default.
- **Built.** `--allow-apt` is a deprecated no-op that the installer accepts and ignores. There is no sudo wrapper for apt and no sudoers entry. Package installs go through the approval-gated root helper (`synus-priv`) like every other root action.
- **Built, opt-in.** `--with-docker` adds `synus` to the docker group. That is root-equivalent and defeats the account split.
- **Built.** On a server with less than 2 GB of RAM the installer creates a 2 GB swapfile (`/swapfile.synus`, mode 0600, added to `fstab`) unless `--no-swap` is given. A preflight (memory, disk, OS, systemd, glibc, uv) runs before the join token is used, so a server that cannot run the agent fails early and the token stays valid.
- **Built.** systemd hardening. The link unit: `NoNewPrivileges`, `ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`, `PrivateDevices`, no capabilities, a system-call filter, restricted address families. The agent unit: `PrivateTmp`, `UMask=0077`, kernel and cgroup protections, and `NoNewPrivileges` and `ProtectSystem=full`.
- **Built.** Lingering is enabled for `synus`, and the `synus-app` helper starts long-lived apps in the user's own systemd manager, so they survive agent restarts and updates (`install.sh`). Programs started any other way still stop with the agent.
- **Built.** `deploy/node/uninstall.sh` (also `synus uninstall`) removes all Synus units, accounts, helpers and the broker, and disables lingering. Removing a server from the panel stops and disables the agent, wipes the link's state and removes its files (`link/internal/link/handlers.go`). The hub serves the script at `GET /uninstall.sh`, and the image ships it next to `install.sh`.

### 5.1 Scoped root broker (approved root actions)

**Built.** Owner decision, 2026-11-12: the agent never gets full sudo. Root work goes through a broker, and every call needs its own approval in chat. The broker, its installer step, the link's request checks (`deploy/node/broker/`, `install_broker` in `install.sh`, `link/internal/link/privileged.go`), the hub's relay of the answer (`httpapi/chat.go`, `linkhub/privileged.go`) and the approval card (**Once** or **Deny** only) are in place.

- `deploy/node/broker/synus-broker` runs as root, started by `synus-broker.path` when a request file appears. Only `synus-link` can write requests. The agent account cannot reach the broker's folders.
- Allowed verbs, and nothing else: `apt.install`, `apt.remove`, `apt.update`; `systemctl` start, stop, restart, enable and status on an allowlist of units or on `synus-managed-<name>.service` units (non-root `User=` required); an nginx site (tested with `nginx -t`, restored if the test fails); `certbot` for one domain; `ufw` allow or deny a port (deny on 22 is refused); writing or removing files under `/etc/synus-managed`.
- Each request carries an approval id. The link writes a grant only after the user answers the card in chat. The grant names the exact request by its sha256, expires within an hour and is single-use. A replayed request is refused even if the first try failed.
- Privileged cards offer only **Once** and **Deny**. "Always" is never offered for root actions.
- Every call writes an audit line to the journal (`synus-broker`).
- Browser libraries stay opt-in (`--with-browser`, built). Package installs have no separate path: they go through `synus-priv` and the broker, so each one gets a card. The old `--allow-apt` flag does nothing.
- **Limit.** An approved `apt.install` still runs package scripts as root. The approval card is the control. Read it.
- **Limit.** A compromised hub can answer approval cards itself (no device signatures, see section 2).

## 6. What an operator can and cannot see

| Item | Hub operator can see it? | Notes |
| --- | --- | --- |
| Email and display name | Yes | |
| Password | No, only a bcrypt hash | |
| Chat messages, agent events, uploaded and created files | Yes | Plain text |
| Task status, steps, approval cards | Yes | |
| Server host, port, fingerprint, resources, install log | Yes | Install log is redacted |
| Secret labels, providers, URLs, notes | Yes | Metadata |
| Model key, **Use on Synus** | Yes, with the master key | Encrypted at rest, decrypted in memory per call |
| Connector tokens | Yes, with the master key | Same |
| Model key, **Locked to my server** | No, normally | Ciphertext deleted on confirmation |
| Website username and password | No, normally | Same |
| SSH password or key | No, normally | In memory up to 10 minutes |
| Node private key, agent API key | No | Never leave the VPS |
| Prompts and replies of VPS runs | Run events, yes. Model traffic too when it uses a **Use on Synus** key (hub proxy). | Locked keys talk to the provider directly |

"No, normally" means: while the hub runs the code we ship and the web app is genuine. An operator who changes the code or the web JavaScript can see more (section 2).

## 7. Known gaps and open items

| Gap | Risk | Status |
| --- | --- | --- |
| Web JavaScript is not signed or pinned | A hub can change the UI and catch secrets before sealing | Gap |
| Release signing is optional and off by default; without it updates trust the hub's sha256 | A compromised hub, Coolify or GitHub account can push code to every server | Accepted. Two-factor login on GitHub and Coolify. |
| No device signature on `run`, `respond`, `push_secret`, `update` | A hub can drive the agent and answer its approvals | Deferred |
| Fingerprint pins live in one browser | A new browser trusts the hub's key on first use | Confirm the fingerprint on the server |
| Hub-stored keys and connector tokens are decryptable by the hub | An operator with the environment can read them | By design. Use locked keys for zero knowledge. |
| The Private Vault opens for any signed-in browser (no passphrase, no lock) | The hub holds each user's vault key sealed under `SYNUS_MASTER_KEY` (PVAULT-API section 14). Anyone with the database and the master key, or a stolen login session, can read the vault (logins, env values, notes, saved sessions, private connector keys) | Owner decision (2026-12-07). Protect the master key, use 2FA on the account, and keep secrets you need to be zero-knowledge as **Locked to my server** values. |
| Chat text and files are plain text | The operator can read chats | Gap |
| Account sign-up is not rate limited | Mass sign-ups | Gap |
| Rate limits reset on restart without Valkey | A restart clears the counters | Set `VALKEY_URL` for shared limits |
| The agent can read its own `.env` | A prompt-injected command can leak locked keys | Partly built: deny patterns (best effort) |
| Rules are read by the model, not enforced | A model can ignore a rule | Gap. Approvals and hard blocks are the enforced layer. |
| "Always allow" cannot be turned off per server; typed reasons on Deny are not passed to the agent | Always stays offered; reasons are lost | Not built |
| Automatic updates cannot be turned off per user | A user cannot pause updates | Not built |
| Telegram or Discord tokens added by hand open an unmanaged channel | Commands outside the panel | Gap for hand-made setups (panel-managed tokens are built) |
| A server can hand work to the user's other servers | Lateral movement after one compromise | Built at the hub (`accept_delegations`); no panel switch yet |
| No canary rollout | A bad version reaches every server | Gap. Rollback on failed health check exists. |

## 8. Rules for changes

- Never log request bodies for auth, secrets or nodes.
- Every route needs auth unless `SYNUS-API.md` lists it as public.
- Never build a shell command from user values. Pass them as separate arguments.
- Keep secrets out of events, errors and logs.
- Any change to sealing, provisioning, auth, the node link, the broker or the installer needs a test, and an update to this file.
- When a control changes, check its claim here against the code and update its status tag.
