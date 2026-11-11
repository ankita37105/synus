# Synus security

Status: current as of 2026-11-11. Each control is tagged:

- **Built**: in the code now. The file is named.
- **Specified**: written in [SYNUS-API.md](SYNUS-API.md), not in the code yet.
- **Gap**: a known weakness. There is a planned fix.

Report vulnerabilities privately to the project owner. Do not open a public issue.

## 1. Honest limits (read this first)

1. **Users are root on their own VPS.** A user (or anyone with root there) can read everything installed, including the agent code, its config and the files that hold keys. We rebrand what users normally see: names, paths, service names and the UI. We do not hide or obfuscate the code, and we do not try to stop a user from looking.
2. **The hub serves the web app.** The web JavaScript comes from the hub. A hub that changes that JavaScript could read what a user types before it is sealed. Planned mitigations: signed static releases, subresource integrity, and a pinned build hash shown in Settings. Until then this is a residual risk.
3. **The hub is the update source.** Servers take agent and synus-link updates from the hub over HTTPS, and check only the sha256 the hub announces. A compromised hub, Coolify account or GitHub account can push code to every server. The browser also trusts the node public key the hub shows. Section 2 explains this. Key pinning is specified but not built. Protect the accounts: enable two-factor login on GitHub and Coolify.
4. **The agent is a fork of Hermes Agent (MIT).** The upstream `LICENSE` must stay in the install folder, and our `NOTICE` ships with it. The bundle build fails if `LICENSE` changes. We do not use Nous or Hermes trademarks.
5. **SSH passwords are used once, in memory.** They are dropped after setup. This is still a trust moment: give Synus a dedicated password or key, and rotate it after setup. The one-line join-token install avoids giving Synus any SSH access, so use that if you care most about this.
6. **Prompt injection cannot be fully fixed.** The agent reads web pages and files. Those can contain instructions meant to hijack it. We limit the damage. We do not claim to stop it.

## 2. Who the zero-knowledge claim covers

Our claim: **the hub cannot read your model keys or website logins from its stored data.** Here is exactly what that covers and what it does not.

**Covered (protects against):**

- A stolen hub database or backup. Secrets are stored only as ciphertext, and the ciphertext is deleted once the VPS confirms it.
- A curious operator who reads storage or logs. Secret values are never returned by the API, and install logs are redacted.
- Bugs that leak stored rows. The stored rows hold no plain-text secrets.

**Not covered (a fully compromised hub can still do these):**

- **Serve modified web JavaScript.** The browser runs whatever code the hub sends, so it can seal to a key the attacker picked, or send secrets anywhere. Planned fix: signed static releases plus a pinned hash shown to the user.
- **Substitute the node public key.** The browser seals to the public key the hub reports for each node. A hub that reports its own key receives the secret. Planned fix: the user confirms the node's fingerprint once in the browser, the browser pins it, and it blocks and warns if the hub later reports a different key. The contract specifies this (`synus-link pubkey --fingerprint`, pinned `{node_id: pubkey}`). **Not built today.**
- **Send run, approval and update frames to a node.** The hub can ask the agent to do anything in its power, including reading a secret file the agent can access, or asking for a website login to be used. Planned fix: a browser-held device key that signs `run`, `respond`, `push_secret` and `update` frames. The node checks those signatures against a key it was paired with out of band. **Not built.**
- **Replace the agent or synus-link with a malicious version.** The hub builds the files and announces their sha256, so a compromised hub can ship malicious code to every server. This is an accepted trade-off (owner decision, 2026-11-11: no release signing keys). The controls are account security (two-factor login on GitHub and Coolify, and limited push access to `main`) and not shipping unreviewed changes.
- **Swap or replay sealed blobs.** A hub can send one secret's ciphertext under another secret's id, or send old ciphertext again. Today nothing checks this. Planned fix: a sealed envelope v1 that includes the secret `id`, `kind` and a timestamp, which the node checks against the frame and against the last value it accepted. The contract specifies this. **Not built.**
- **See SSH setup credentials.** During SSH setup the hub holds the password or key in memory for up to 10 minutes. A hub that is compromised at that moment can read them. The join-token path (the user pastes one command on the VPS) never gives the hub SSH access. For security-conscious users, use that path.
- **See chat text.** Chat messages and agent events are stored in plain text, so the operator can read them.

**Bottom line:** the zero-knowledge claim protects stored data. It does not protect against a hub that is actively malicious. Until the planned signing and pinning are built, do not describe Synus as "nobody can see your keys" without this caveat.

## 3. What we protect, and from whom

| Asset | Where it lives | If it leaks |
| --- | --- | --- |
| Model API keys | VPS `~/.synus/.env`. Ciphertext on the hub only until the VPS confirms. | Someone spends the user's money |
| Website logins | VPS `~/.synus/secrets/env.json`. Ciphertext on the hub only until confirmed. | Account takeover on those sites |
| SSH setup credential | Hub memory, up to 10 minutes | Root on the user's VPS |
| Node private key | VPS `~/.synus/link/key` (0600) | Decrypts future secrets sent to that node |
| Node token | VPS `link/state.json` (0600). Hub stores only a hash. | Impersonate the VPS to the hub |
| Session token | Browser cookie | Act as the user until it expires |
| Chat history | Hub SQLite vault | Private conversations |
| Hub secrets (`SYNUS_TOKEN_SECRET`, `SYNUS_MASTER_KEY`) | Coolify environment | Forge sessions, open hub-sealed data |

**Who might attack:** an anonymous internet visitor; a registered user trying to reach another user's data; a web page or file the agent reads (prompt injection); a model that produces bad output; an operator who makes a mistake (leaked environment, wrong volume).

**Trust boundaries:** browser to hub (HTTPS). Hub to VPS (WSS with a node token, and SSH during setup). VPS to agent (loopback only). Agent to the internet (web pages, model providers, sites where logins are used).

## 4. Controls

### 4.1 Sealed secrets

- **Built.** The browser encrypts each secret with libsodium `crypto_box_seal` to the target node's X25519 public key (`web-panel/src/lib/crypto/seal.ts`). There is one ciphertext per node.
- **Built.** The hub keeps the ciphertext only while the node has not confirmed it, and clears it on confirmation (`AckSecret` in `engine-go/internal/store/secrets.go`).
- **Built.** `GET /api/secrets` never returns ciphertext or key values.
- **Built.** synus-link opens the box with its private key. It logs only the secret ID and label, never the value.
- **Specified, not built.** Envelope v1 (id, kind, timestamp checked by the node), node key fingerprint pinning, and the device signature on frames. See section 2.
- **Limit.** A secret sent to node A cannot be read on node B. A new VPS needs its secrets entered again. "Copy from node A" is planned.
- **Limit.** The hub still sees labels and metadata (provider, site URL, notes).

### 4.2 SSH setup credentials

- **Built.** Used once for setup. Held in memory only, for up to 10 minutes before the user must confirm (`CredTTL`, `engine-go/internal/provision/provision.go`). Wiped after use.
- **Built.** Never written to disk, the database, or sync events.
- **Built.** Install output is redacted before it reaches the user. Passwords, tokens, PEM keys, bearer tokens and long random strings become `[redacted]` (`provision/redact.go`). Lines are capped at 400 characters.

### 4.3 Host key pinning (SSH setup)

- **Built.** The hub reads the server's host key first and shows its SHA256 fingerprint. Setup runs only if the user's confirmed fingerprint matches (`ErrFingerprintMismatch`).
- **Built.** The SSH session then accepts only that exact key (`ssh.FixedHostKey`), so a change in the middle is refused.

### 4.4 Address checks (SSRF deny-list, setup path)

- **Built.** Refused: loopback, private, link-local (this includes cloud metadata at 169.254.169.254), reserved and unspecified addresses (`engine-go/internal/provision/hostcheck.go`).
- **Built.** Refused before DNS: `localhost`, `*.localhost`, `*.internal`, `*.local`, `*.localdomain`, `*.home.arpa`, `*.lan`, `metadata.google.internal`.
- **Built.** If a name resolves to any blocked address, it is refused, even when another address is public.
- **Built.** The hub connects to the checked IP, not the name. This blocks DNS rebinding.
- **Built.** Ports allowed: 22 and 1024 to 65535.
- **Built.** `SYNUS_ALLOW_PRIVATE_HOSTS=1` turns the check off. Development only.
- **Limit.** The check covers setup. The agent's own browsing runs on the VPS and is not covered.

### 4.5 Tokens

- **Built.** Node tokens and join tokens are stored as SHA-256 hashes. The plain value is never stored.
- **Built.** Join token: valid 30 minutes, works once.
- **Built.** Node token: sent only in the `Authorization: Bearer` header.
- **Built.** Node registration and bundle downloads are rate limited per IP.

### 4.6 Passwords and sessions

- **Built.** Passwords use bcrypt (default cost). Minimum 8 characters (`auth.go`, `handlers.go`).
- **Built.** Session token: HMAC-SHA256 signed, valid 30 days (`sessionTTL`). The signing key is `SYNUS_TOKEN_SECRET`. The hub refuses to start with a key shorter than 32 bytes.
- **Built.** Cookie `synus_session`: HttpOnly, Secure, SameSite=Lax.
- **Built.** Login: 10 attempts per 15 minutes, per IP and per account. Register: 30 per 10 minutes per IP.
- **Gap.** Tokens cannot be revoked before they expire. Logout only clears the cookie. Rate-limit counters live in memory and reset on restart. Planned: a per-user token version and shorter sessions.

### 4.7 CSRF and WebSocket origin

- **Built.** Cookie-authenticated writes (POST, PUT, DELETE) must send `Content-Type: application/json`. If an `Origin` header is present, it must match the host (`csrfSafe` in `engine-go/internal/httpapi/api.go`). A cross-site HTML form cannot send this without a preflight.
- **Built.** The sync WebSocket uses the library's default origin check, with no override set. A cross-site page cannot open it with the user's cookie.

### 4.8 Tenant isolation

- **Built.** The user ID comes from the verified token only, never from the request body.
- **Built.** Hub queries are scoped to that user ID. Node acknowledgements check that the user owns both the secret and the node (`AckSecret`).
- **Built.** Each user's chats and events are in their own SQLite file (`vaults/<user_id>.db`). The store checks user IDs against a safe pattern before it builds a file path, and a test covers path traversal (`store.go`, `store_test.go`).
- **Limit.** All users share one hub process. A bug in the hub affects everyone.
- **Limit.** This is isolation by code, not by encryption. The operator can read all data on disk.

### 4.9 Agent API on loopback

- **Built.** The agent API listens only on `127.0.0.1:8650`. The installer refuses to finish if `API_SERVER_HOST` is not 127.0.0.1 (`deploy/node/install.sh`).
- **Built.** A random 32-byte `API_SERVER_KEY` is created per install and kept in the agent's `.env` (0600).
- **Built.** The agent dashboard is disabled.
- **Limit.** Anything running as the same user on the VPS can read `.env`.

### 4.10 Approvals and rules

- **Built.** Approval mode `smart` is the default. A reviewer model approves routine commands and escalates risky ones. `manual` asks for every dangerous command. `off` keeps only the hard blocks (`overlay/config/config.yaml.tmpl`).
- **Built.** Unattended runs (scheduled jobs, cron, single queries) deny dangerous commands. Nobody is there to answer.
- **Built.** A short hard-block list (for example, reading vault files from the terminal) applies in every mode. These are glob patterns. They are best effort.
- **Built.** The user's rules (`auto`, `when_told`, `ask_first`, `hand_off`) are written to `permissions.json` and `synus-rules.md`, and added to every run.
- **Limit.** Rules are guidance the model reads. They are not enforced by code. The approval prompts and hard blocks are the enforced layer.
- **Limit.** When a user types text with an approval answer, the text is not forwarded. Only approve or deny is sent (see `link/README.md`).

### 4.11 Logging and redaction

- **Built.** synus-link logs frame types, IDs and labels only. A test checks that secret values, the node token and the API key never appear in debug logs (`link/README.md`).
- **Built.** Provisioning output is redacted (see 4.2).
- **Limit.** Chat text is stored in plain text on the hub. Do not paste secrets into chat. Website logins go through the private env form.

### 4.12 Updates and supply chain

- **Built.** The bundle sha256 is checked against the value the hub sent in the update frame. The installer checks it against the response header. Unsafe tar paths are refused. Version strings must match `^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`.
- **Built.** A failed update rolls back to the previous version and reports `rolled_back: true`.
- **Built.** The VPS never needs GitHub credentials. Bundles come from the hub.
- **Built.** Each deploy builds the agent bundle and synus-link from the same commit in the hub image (Dockerfile). There is no release signing. See section 2.
- **Gap.** `install.sh` fetches the `uv` installer from astral.sh and the NodeSource setup script without a pinned checksum. Both run with root rights on the VPS. Planned: pin them.
- **Gap.** No canary rollout. Each push reaches every connected server.

### 4.13 Prompt injection

- **Built.** Approvals, hard blocks, least privilege on the VPS, and the rules in `SYNUS.md`: never print secrets, and ask before sending messages or publishing.
- **Limit.** A model can still be fooled into a bad step that the user approves. There is no complete fix. The goal is to limit the damage.
- **Limit.** Scheduled jobs have no one to approve them, so they are designed to avoid risky commands.

### 4.14 Website logins used by the agent

- **Built.** The agent uses a login through `synus-secrets run <label> -- <command>`. The values go into that command's environment, so the agent does not need to print them.
- **Limit.** Any command can print its own environment. A prompt-injected or careless command could leak a login. Only store logins for sites the user is happy to automate.

## 5. Privileges on the VPS

What is installed today, from `deploy/node/install.sh`:

- **Built.** Both services run as the `synus` user. Its password login is locked (`passwd -l`).
- **Built.** `/etc/sudoers.d/synus` allows `synus` to start, stop, restart and check the two Synus services, and to disable synus-link during uninstall.
- **Built, with a caveat.** The installer also allows `apt-get update` and `apt-get install` without a password. This is **on by default**. Use `--no-sudo-apt` to remove it. **`apt-get install` runs package scripts as root, so it is effectively root.** It protects against accidents, not a hostile prompt.
- **Built.** Docker is off by default. `--with-docker` adds `synus` to the docker group, which is root-equivalent.
- **Built.** The agent unit sets `PrivateTmp=true`. Nothing else in systemd is hardened yet.
- **Specified, not built.** A separate `synus-link` user, so the link daemon and the agent do not share an account. Today both run as `synus`.
- **Specified, not built.** Apt installs through a fixed wrapper that is opt-in, instead of a raw sudo rule.
- **Specified, not built.** More systemd hardening (for example `NoNewPrivileges`, `ProtectSystem`, `ProtectHome` and capability limits).

Until the planned split exists, treat `synus` as one account. A compromise of the agent gives access to the link key, the node token and the agent keys.

## 6. What an operator can and cannot see

| Item | Hub operator can see it? | Notes |
| --- | --- | --- |
| Email and display name | Yes | Stored in clear |
| Password | No, only a bcrypt hash | |
| Chat messages and agent events | Yes | Plain text (see 4.11) |
| Task status, step titles, approval requests | Yes | |
| Node host, port, fingerprint, resources | Yes | |
| Secret labels, providers, site URLs, notes | Yes | Metadata only |
| Model API key value | No, normally | Deleted from the hub on confirmation. Exists only on the VPS. |
| Website username and password | No, normally | Same |
| SSH password or private key | No, normally | In memory for up to 10 minutes, then dropped |
| Node private key | No | Never leaves the VPS |
| Agent API key | No | On the VPS only |
| Install log | Yes, redacted | |
| Ciphertext while pending | Yes, but cannot decrypt | |

"No, normally" means: as long as the hub runs the code we ship and the web app is genuine. An operator who changes the code or the web JavaScript can see more (section 2). An operator with root on the hub server can read the SQLite files and the memory of the running hub. So "cannot see" describes the design and normal operation, not an absolute guarantee.

## 7. Known gaps and planned fixes

| Gap | Risk | Planned fix |
| --- | --- | --- |
| The browser trusts the node public key the hub reports | A hub can receive secrets meant for a node | Fingerprint pinning and envelope v1 (specified) |
| No release signing; updates trust the hub's announced sha256 | A compromised hub, Coolify or GitHub account can push code to every server | Two-factor login on GitHub and Coolify. Owner decided against signing keys. |
| No device signature on `run`, `respond`, `push_secret`, `update` | A hub can drive the agent | Device key paired with the node out of band (planned) |
| Sealed blobs are not bound to their id or kind; no replay check | A hub can swap or replay secrets | Envelope v1 with id, kind, timestamp (specified) |
| Web JavaScript is not signed or pinned | A hub can change the UI | Signed static releases, SRI, pinned hash in Settings (planned) |
| Data folders are created with mode 0755 (`store.go`) | Other local users on the host could read the database files | Create folders 0700 and files 0600 |
| Session tokens cannot be revoked before expiry | A stolen token works until it expires | Per-user token version, shorter sessions (planned) |
| Rate limits are in memory and reset on restart | A restart clears the limits | Valkey-backed limits (coming) |
| Chat text is stored in plain text | The operator can read chats | Encryption at rest (later) |
| `install.sh` fetches `uv` and NodeSource without pinned checksums | Upstream compromise runs as root on the VPS | Pin versions and checksums (planned) |
| The installer runs both services as `synus` and grants apt by default | One compromise reaches everything on the VPS | Separate link user, opt-in apt wrapper, systemd hardening (specified) |
| No canary rollout | A bad version reaches every connected server | None yet. Test before pushing to `main`. Rollback on failure already exists. |
| Approval replies drop the typed text | User input is lost on approval | Pass text to the agent (planned) |
| Rules are read by the model, not enforced | A model can ignore a rule | Enforce in the agent (planned) |

## 8. Rules for changes

- Never log request bodies for auth, secrets, or nodes.
- Every route needs auth unless `SYNUS-API.md` lists it as public.
- Never build a shell command from user values. Pass them as separate arguments.
- Keep secrets out of events, errors and logs.
- Any change to sealing, provisioning, auth, the node link or the installer needs a test, and an update to this file.
