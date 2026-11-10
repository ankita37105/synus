# Nexus Security Threat Model

Status: living document. Written against the code in the repository on 2026-11-10.
Every "Current mitigation" entry is anchored to a real file. Anything not yet
implemented is labelled **NOT IMPLEMENTED** or **GAP**; nothing here should be read
as a claim that a hardening item is in place unless a source file is cited.

Scope: the single-VPS `nx-hub` Go binary (`engine-go/`), the Python `nx_worker`
(`worker/`), the web panel and Android clients (only as consumers of tokens and
cookies), and the opt-in user-VPS provisioning flow. Out of scope: Coolify/Traefik
host hardening, upstream LLM provider security, the physical VPS.

Anchors used below:
- `contracts.go` = `engine-go/internal/contracts/contracts.go`
- `API.md` = `docs/API.md`
- Source paths are relative to the repo root.

## 0. Assets, actors, trust boundaries

| Asset | Where it lives | Impact if lost |
| --- | --- | --- |
| BYOK provider keys and the platform wholesale key | `control.db` `api_keys.enc_secret`, env `NX_WHOLESALE_KEY` | Direct financial loss to users and the operator |
| `NX_MASTER_KEY` | process env (`engine-go/cmd/nx-hub/main.go`) | Decrypts every stored key |
| Session HMAC secret | `Deps.TokenSecret` (`engine-go/internal/httpapi/api.go`) | Forge a session for any user |
| Credit balances | `control.db` `credits` | Free inference, billed to the operator's wholesale key |
| Per-user vault (threads, messages, RAG chunks) | `<dataDir>/vaults/<userID>.db` | Private conversation disclosure |
| User VPS SSH credentials | request body of `POST /api/vps` (`API.md`) | Root on a customer machine |
| Worker token (`NX_WORKER_TOKEN`) | worker env (`worker/nx_worker/config.py`) | Run tasks as that user |

Trust boundaries: (1) internet to Traefik to hub; (2) hub to upstream LLM providers;
(3) hub to worker (HTTP poll, `worker/nx_worker/client.py`); (4) worker to arbitrary
web pages and model-generated code; (5) hub to a user-owned VPS over SSH.

Primary attacker profiles: an anonymous internet client; a malicious registered
tenant; a web page or document the agent reads (indirect prompt injection); a
compromised or malicious model output; an operator mistake (lost key, leaked env).

---

## 1. API-key encryption at rest (AES-GCM master key, rotation)

**Risk.** Compromise of `control.db` (backup leak, volume snapshot, SQL read bug)
exposes provider keys unless they are sealed. Loss or change of the master key makes
every stored key unrecoverable. A weak or derived master key reduces the benefit.

**Current mitigation (real).**
- `engine-go/internal/store/crypto.go`: AES-256-GCM, random 12-byte nonce per seal
  (`crypto/rand`), stored as `nonce||ciphertext`. GCM authentication detects tampering
  of a stored blob.
- `SaveKey` seals before insert; `ResolveKey` decrypts only at use time
  (`engine-go/internal/store/control.go`). `contracts.APIKey.EncSecret` carries
  plaintext on input and sealed bytes in storage, per `contracts.go`.
- `API.md` states the secret is never returned by `POST /api/keys`.
- `docs/DEPLOY.md` documents `NX_MASTER_KEY` as required and tells operators to back
  it up separately from the data.

**Gaps (honest).**
- **GAP: key derivation is a bare SHA-256.** `normalizeKey` hashes whatever the operator
  supplies. A low-entropy passphrase therefore yields a low-entropy AES key, and there
  is no KDF cost or salt. The documented path (a base64 32-byte random key from
  `genkey.sh`) is safe; the code does not enforce it.
- **GAP: no associated data.** `gcm.Seal(nonce, nonce, plaintext, nil)` binds nothing to
  the row. A privileged DB writer can copy user A's `enc_secret` into user B's row and it
  will decrypt. Low severity (requires DB write) but cheap to close.
- **NOT IMPLEMENTED: key rotation.** There is a single master key, no key version byte
  in the blob, and no re-encryption tool. Changing `NX_MASTER_KEY` breaks decryption
  (`docs/DEPLOY.md` lists this as a known failure mode).
- **GAP: the key is process memory plus env.** Anyone who can read `/proc/<pid>/environ`
  or `docker inspect` gets it. The decrypted provider key also lives in Go heap while a
  request is in flight.
- **GAP: `ResolveKey` picks the newest row** (`ORDER BY created_at DESC LIMIT 1`) while
  `SaveKey` upserts on `id`; the API text says "saving a key replaces it" but old rows
  persist and remain decryptable. Old secrets are not purged on replace.
- No audit log of key reads.

**Recommended hardening.**
1. Prefix blobs with a version byte and a key ID: `v1 || kid || nonce || ct`. Hold a
   keyring (`NX_MASTER_KEYS=kid1:base64,kid2:base64`; first is primary). Decrypt by `kid`,
   always encrypt with primary.
2. Add `nx-hub rekey` that re-seals all rows in one transaction per batch, then allow
   retiring the old key. Rotate on a schedule and on any suspected exposure.
3. Use `user_id || provider || key_id` as GCM additional data to bind ciphertext to its row.
4. Require exactly 32 decoded bytes at startup; reject anything else rather than hashing
   it. If passphrases must be supported, use scrypt/Argon2id with a stored salt.
5. On replace, delete (not just supersede) the old row. Keep a tombstone for audit only.
6. Never log request bodies on `/api/keys`; redact `secret` in any error path.
7. Longer term: envelope encryption with a per-key data key wrapped by the master key, or a
   KMS/secret-store-backed master key so the raw key is not in env.

---

## 2. Session-token authentication

**Risk.** Token forgery, theft, replay after logout or password change, credential
stuffing, CSRF via the cookie path, cross-site WebSocket hijacking.

**Current mitigation (real).** `engine-go/internal/httpapi/auth.go`:
- Stateless token `base64url(userID|expiry).HMAC-SHA256`, verified with
  `subtle.ConstantTimeCompare`; expiry checked server-side; 30 day TTL (`sessionTTL`).
- Passwords stored with bcrypt (`DefaultCost`); minimum length 8 enforced in
  `handlers.go`.
- Cookie `nx_session` is `HttpOnly`, `Secure`, `SameSite=Lax` (`handlers.go`
  `issueSession`).
- 1 MiB body cap with unknown-field rejection (`api.go` `decodeJSON`); WebSocket inbound
  frames capped at 64 KiB (`engine-go/internal/sync/serve.go`).
- The WebSocket upgrade uses `websocket.Accept` with no `InsecureSkipVerify`/
  `OriginPatterns` override, which means the library's same-origin check applies by
  default. I did not run a test to confirm this behaviour; verify it.
- Worker uses a separate long-lived worker token exchanged for a short-lived access
  token (`worker/nx_worker/client.py` `login`); note the hub-side handler for
  `/api/worker/*` was not present in the `httpapi` package when this was written, so its
  security properties are **unverified**.

**Gaps (honest).**
- **GAP: no revocation.** Tokens are stateless; logout, password change, or account
  compromise cannot invalidate a 30 day token. There is no `jti`, no per-user token
  epoch, and no server-side denylist.
- **GAP: random per-process secret by default.** `newTokenSigner` generates a random
  secret if `TokenSecret` is empty, so a restart silently logs everyone out. Worse, if
  `crypto/rand` fails it falls back to an **all-zero secret**, which is forgeable by anyone
  (the code comment acknowledges this). This must be a hard failure.
- **GAP: the token carries no scope.** The same token authorizes `/api/keys`, the gateway
  and the WebSocket. A token pasted into a third-party OpenAI SDK as an "API key" (the
  documented usage in `API.md`) can also rotate BYOK keys and read billing.
- **NOT IMPLEMENTED: rate limiting / lockout** on `/api/login` and `/api/register`. bcrypt
  cost is the only brake, and it is also a CPU DoS vector on a 2 vCPU box.
- **GAP: email enumeration** via `409 email already registered`.
- **GAP: no email verification or password reset** (project decision: no email), so there
  is no recovery and no proof of email ownership.
- **GAP: the bearer path and the cookie path are both accepted** (`api.go`). With the cookie,
  state-changing POSTs rely on `SameSite=Lax` alone; there is no CSRF token or `Origin`
  check on REST.
- Token in the `Authorization` header is also logged by any proxy that logs headers.

**Recommended hardening.**
1. Fail startup if `TokenSecret` is shorter than 32 bytes; delete the zero-secret fallback.
   Support two secrets (current and previous) for rotation.
2. Add a per-user `token_epoch` column; embed it in the token and compare on verify
   (one indexed lookup, cached). Bump on password change or "log out everywhere".
3. Split credentials by purpose: a short-lived session token for the panel, and separate
   revocable, scoped, hashed API keys (`nxk_...`, stored as SHA-256) for the gateway only.
4. Shorter TTL (for example 24 h) with sliding refresh instead of 30 days.
5. Per-IP and per-email token buckets on login/register, with exponential lockout; return
   an identical response for existing and new emails on register.
6. Reject cross-origin state-changing requests that arrive via cookie (check `Origin` or
   `Sec-Fetch-Site`); explicitly set `OriginPatterns` for the WebSocket.
7. Add `Cache-Control: no-store` on auth responses; strip `Authorization` from access logs.

---

## 3. Credit-metering abuse and race conditions

**Risk.** Free or negative-balance inference billed to the operator's wholesale key;
double-spend via concurrency; metering divergence from real upstream cost; unbounded
cost from one request.

**Current mitigation (real).**
- `Store.Debit` is a single conditional `UPDATE ... WHERE balance_microusd >= ?`
  (`engine-go/internal/store/control.go`), which is atomic and cannot take a balance
  below zero. `ErrInsufficientCredit` is returned otherwise. SQLite uses one writer
  connection (`openDB` sets `MaxOpenConns(1)`), serializing writes.
- Gateway rejects at `balance <= 0` with `402` (`engine-go/internal/httpapi/chat.go`).
- Usage rows are written (`RecordUsage`) so an audit trail exists; money is integer
  micro-USD per `contracts.go` (`CostMicroUSD int64`), avoiding float drift.

**Gaps (honest). These are the highest-impact findings in this document.**
- **GAP (critical): check-then-act, no reservation.** `chat.go` reads the balance, then
  makes the upstream call, then debits **after** the response. N concurrent requests
  at a balance of 1 micro-USD all pass the `> 0` check and all run in full. Each
  completion is large and expensive; the debits then fail individually.
- **GAP (critical): debit failure is swallowed.** `_ = s.deps.Store.Debit(...)`. If the
  post-hoc debit hits `ErrInsufficientCredit` (balance now lower than cost) the user keeps
  the full reply and pays nothing, or only part. The comment in the code calls this
  intentional ("must not drop the reply"); it is an unbounded free-use path against the
  `nexus` key kind.
- **GAP: no per-request cost ceiling.** No `max_tokens` clamp or pre-estimate, so a single
  request can exceed the remaining balance by a large factor. Streaming has no mid-stream
  cutoff when the balance is exhausted.
- **GAP: BYOK is not debited** (by design, `API.md`) but that means a BYOK user costs the
  operator only compute; confirm `kind=byok` can never fall through to the wholesale key
  when the user's key is missing or invalid. Review `gateway.go` key resolution for that
  fallback.
- **GAP: sub-agent DAG fan-out multiplies cost.** `Supervisor.Run` calls the gateway once
  per node with `UserID` set (`engine-go/internal/subagent/supervisor.go`); if those calls go
  through the same metering path the balance race above is amplified by DAG width. If
  they call the gateway directly without the HTTP-layer debit, the DAG is **unmetered**.
  I did not trace which; it must be verified.
- **GAP: usage and debit are not one transaction.** A crash between `Debit` and
  `RecordUsage` leaves money taken with no usage row (or the reverse).
- **GAP: pricing table drift** (`engine-go/internal/gateway/pricing.go`): a model absent
  from the table may price at zero, making it free. Verify the unknown-model behaviour.
- **NOT IMPLEMENTED:** per-user rate limits, concurrency caps, daily spend caps, anomaly
  alerts, or idempotency keys on retried requests.
- Top-up via payment webhooks is covered in section 3a.

**Recommended hardening.**
1. **Reserve, then settle.** Before calling upstream, atomically hold an upper-bound
   estimate: `UPDATE credits SET balance = balance - :hold, held = held + :hold WHERE
   user_id = :u AND balance >= :hold`. After the call, settle to actual cost and release
   the difference in a single transaction together with the `usage` insert. Release the
   hold on every error path (`defer`).
2. Clamp `max_tokens` to what the hold can afford; cancel the upstream stream when
   running cost crosses the hold.
3. Treat a failed settle as a loud error (log, alert, mark account for review and block
   further requests) rather than `_ =`.
4. Per-user concurrency limit (for example 3 in-flight) and token-bucket rate limit.
5. Unknown model means reject (`400`), never price zero.
6. Route all sub-agent calls through the same reserve/settle path with a per-DAG budget
   passed in context; abort remaining nodes when the budget is hit.
7. Make `usage.id` unique and accept a client `Idempotency-Key` to dedupe retries.
8. Add a reconciliation job: sum of `usage.cost_microusd` plus current balance should
   equal sum of top-ups; alert on divergence.

---

## 3a. Payment gateways and webhooks (Razorpay, NOWPayments)

**Risk.** Forged webhooks crediting free balance, replayed or duplicated webhooks
double-crediting, underpaid or wrong-currency payments being credited in full,
checkout spam, leaked gateway secrets. See `docs/PAYMENTS.md`.

**Current mitigation (real).**
- Webhooks are unauthenticated by session but signature-verified over the raw body
  in constant time: Razorpay `X-Razorpay-Signature` (HMAC-SHA256), NOWPayments
  `x-nowpayments-sig` (HMAC-SHA512 over key-sorted JSON)
  (`engine-go/internal/payments/razorpay.go`, `nowpayments.go`). A bad signature is `401`.
- Credit and price are fixed server-side when the order is created
  (`payment_orders` in `control.db`). Client input never sets them, except a custom
  amount bounded to US$1 to US$1000.
- The webhook's provider, currency and amount must match the stored order, or nothing
  is credited.
- Settlement is one SQLite transaction and idempotent: `CompleteOrder` only updates a
  row whose status is not already `paid` (`engine-go/internal/store/orders.go`), so
  retries and replays never credit twice.
- NOWPayments credits only on `finished`; partial and intermediate statuses are ignored.
- Checkout is limited to 20 per user per hour.
- Gateways are dormant unless fully configured; partial config disables the gateway
  and logs a warning.
- `NX_DEV_FREE_CREDITS` only applies when the gateway is not configured.

**Gaps (honest).**
- **GAP: no automatic clawback.** Refunds and chargebacks do not reduce credit
  (NOWPayments `refunded` marks the order failed but a paid order is not reversed).
  Handle manually.
- **GAP: late payments still credit** on expired or failed orders (intended, since the
  money arrived), but it means order status alone does not prove no money moved.
- **GAP: no replay window.** Signatures carry no timestamp; replay safety relies on
  idempotent settlement.
- Gateway secrets are plain env vars. Use Coolify secrets, scope Razorpay keys to
  test mode until launch, and rotate on any exposure.
- **Never set `NX_DEV_FREE_CREDITS` in production.** If a gateway is missing or
  misconfigured, it would grant unpaid credit instead of failing with `503`.

---

## 4. SSRF in the worker browser tool

**Risk.** The agent can be steered (directly by a user, or by prompt injection from a page)
to fetch internal addresses: cloud metadata (`169.254.169.254`), the hub itself, other
containers on the Coolify network, or the worker's own loopback services.

**Current mitigation (real)** in `worker/nx_worker/tools/browser.py`:
- Only absolute `http`/`https` URLs with a hostname (`_check_url`).
- Resolves the hostname with `getaddrinfo` and refuses any address that is private,
  loopback, link-local, reserved or multicast (`ipaddress` flags). All returned A/AAAA
  records are checked, not just the first.
- Top-level **navigation requests** are re-validated in a Playwright route handler
  (`_Page.guard`), which covers HTTP redirects and `window.location` navigations.
- A fresh isolated browser context per call; concurrency capped at 3; 30 s navigation
  timeout; text output capped at 50 000 characters.
- The worker image runs as non-root UID 10001 (`worker/Dockerfile`).

**Gaps (honest).**
- **GAP: DNS rebinding / TOCTOU.** The address is resolved by the tool, then Chromium
  resolves the name again on connect. A hostname whose TTL-0 answer flips from public to
  `127.0.0.1` between the two lookups defeats the check. The same applies to every
  redirect hop.
- **GAP: sub-resources are not checked.** The route guard only validates
  `is_navigation_request()`. Images, scripts, `fetch`/XHR, iframes' sub-requests, and
  `<link>` loads to private addresses are `route.continue_()`d. A malicious page can
  therefore make the worker's browser probe the internal network from inside the page
  (blind SSRF, plus read-back for any CORS-permissive internal service) and the
  scrape/screenshot tools will return what rendered.
- **GAP: IPv4-mapped / alternative encodings.** `ipaddress` handles `::ffff:127.0.0.1`
  on recent Python versions, but this relies on the interpreter version. `is_global` is a
  stricter allow-list check than the current deny-list of flags; it is not used.
- **GAP: `--no-sandbox`.** Chromium is launched with `--no-sandbox` (needed in many
  containers), so a renderer exploit lands as the `nx` user with no browser sandbox.
- **GAP: no network-level egress policy.** Nothing prevents the worker container from
  reaching the metadata endpoint or the hub's internal listener if the app-level check is
  bypassed. The browser has no proxy and no allowed-port list.
- **GAP: other tools bypass this guard entirely.** `exec_shell` / `exec_python`
  (`worker/nx_worker/tools/codeexec.py`) run with full network access, so
  `curl http://169.254.169.254/` works. The SSRF boundary only holds if the exec tools are
  disabled or egress is blocked at the network layer. rlimits and a scrubbed environment
  are the only restrictions there; there is no network namespace, seccomp or filesystem
  jail, and on non-POSIX hosts rlimits are skipped.
- Downloaded content or `file://`: `file:` scheme is rejected by `_check_url` for the first
  URL, and navigation requests are re-checked, so only the sub-resource gap applies.

**Recommended hardening.**
1. Enforce the policy where Chromium resolves: launch with a dedicated egress proxy
   (`proxy={"server": ...}`) that resolves and connects itself, rejecting non-global IPs after
   resolution and pinning the connection to the validated IP. This closes rebinding and
   the sub-resource hole at once.
2. If no proxy: route **all** requests in the guard (not only navigations) through
   `_check_url`, accept the performance cost, and block ports other than 80/443.
3. Replace the deny-list with `ip.is_global` (and keep the explicit denies).
4. Run the worker container on an isolated Docker network with an egress firewall that drops
   RFC1918, link-local (169.254.0.0/16), and the hub's address (the hub is reached via a
   single allowed route). Block IMDS at the host as well.
5. Run Chromium with its sandbox on (use a seccomp profile / `--cap-add=SYS_ADMIN`-free
   user-namespace setup, or gVisor) instead of `--no-sandbox`.
6. Make `exec_*` opt-in per user/skill, and run it in a separate container or microVM with
   no network by default.

---

## 5. VPS provisioning credential handling

**Risk.** `POST /api/vps` takes a user's SSH private key and the hub is meant to SSH in
and `docker run` the node image (`API.md`, `docs/ARCHITECTURE.md` `provisioner`). The hub
becomes a high-value store of customer root credentials, and a confused-deputy that can be
pointed at arbitrary hosts.

**Current state (real).**
- The provisioner is **NOT IMPLEMENTED** in this repository. `handleVPS` in
  `engine-go/internal/httpapi/handlers.go` validates `host`, emits a `status` sync event and
  returns `202`. It does not decode, store or use an SSH key, and there is no SSH client code.
- **Doc/code mismatch to reconcile:** `API.md` documents the request fields `ip`,
  `ssh_user`, `ssh_port`, `ssh_private_key` and the response `{id, ip, status}`. The handler
  reads `host`, `ssh_user`, `ssh_port`, `provider` and returns `{node_id, host, status}`.
  Because `decodeJSON` rejects unknown fields, a client following `API.md` and sending
  `ssh_private_key` currently gets `400`. This is a safe failure mode today, but it must be
  settled before the provisioner lands.
- `vps_nodes(id, user_id, ip, status)` in `docs/ARCHITECTURE.md` has no column for key
  material, which is the right default.

**Risks once implemented.**
- Persisting the private key (even sealed) makes the hub a credential honeypot.
- **SSRF via the provisioner:** a user supplies `ip` = `127.0.0.1`, `169.254.169.254`, or an
  internal Coolify host and the hub SSHes to it, port-scanning the internal network
  (`ssh_port` is user controlled).
- **Host key trust:** accepting any host key (`InsecureIgnoreHostKey`) allows MITM between
  hub and VPS during the first connection.
- **Command injection** if any user value (user, image tag, env) is interpolated into a
  remote shell string.
- Keys leaking into logs, error messages or sync events (`appendAndPublish` already writes
  provisioning status into the user's event log).
- Running `docker run` as `root` with a mutable image tag is a supply-chain risk to the
  customer's machine.

**Recommended hardening (design requirements for the provisioner).**
1. **Never store the key.** Hold it in memory for the duration of the job only, zero it
   after, and exclude it from structs that are logged or marshalled. Prefer a flow where the
   user runs a one-line installer themselves (pull model: the node connects out to the hub
   with a worker token) so no SSH credential ever reaches the hub. This is the strongest
   option and matches how `nx_worker` already works (outbound-only polling).
2. If SSH push is kept: validate the target with the same global-IP, port allow-list and
   resolve-then-pin logic as section 4; deny private and metadata ranges; only ports 22 or an
   explicit allow-list; rate-limit provisioning per user.
3. Pin the host key: show the fingerprint to the user and require confirmation (TOFU stored
   per node), never ignore host keys.
4. Use `golang.org/x/crypto/ssh` with argv-style execution of a fixed script; pass values as
   validated, quoted parameters, never string-concatenated shell.
5. Pin the node image by digest, not tag; run the container as non-root, read-only rootfs,
   no `--privileged`, memory/CPU limits.
6. Encourage a dedicated, least-privileged deploy user and tell users to revoke the key after
   provisioning (the UI should say so).
7. Redact all key material in logs and events; add a test that a key never appears in a
   marshalled event.

---

## 6. Multi-tenant SQLite vault isolation

**Risk.** One tenant reading or writing another tenant's threads, events, or RAG chunks
through a path-handling bug, a missing user filter, or shared-state leakage.

**Current mitigation (real).**
- Physical isolation: one SQLite file per user, `<dataDir>/vaults/<userID>.db`
  (`engine-go/internal/store/store.go` `vault`). Every vault method on the `Store` takes a
  `userID` (see `contracts.go`: `AppendEvent`, `EventsSince`, `SaveMessage`, `UpsertChunk`,
  `HybridSearch`), so a cross-tenant query would require opening the wrong file rather than
  forgetting a `WHERE`.
- `userID` originates from the verified token (`userIDFrom(ctx)` in the handlers), never
  from a request body or query parameter. `GET /api/events?since=` takes only an integer.
- `userID` values are server-generated random IDs (`randomID` / `newID`), so path
  characters do not occur in practice. `vault()` rejects only the empty string.
- Per-vault connection with WAL, busy timeout, single writer (`openDB`).

**Gaps (honest).**
- **GAP: path construction trusts the ID.** `filepath.Join(dataDir, "vaults", userID+".db")`
  with no charset check. Safe only while IDs are server-generated; any future path where
  `userID` is attacker-influenced (for example an SSO subject, or a worker-supplied
  `user_id` from `/api/worker/login`) becomes a path-traversal. Add an allow-list check.
- **GAP: file permissions.** `MkdirAll(..., 0o755)` makes `control.db` and the vaults
  world-readable on the host/volume to any local user or sibling container sharing the volume.
  `control.db` contains sealed keys, password hashes and balances.
- **GAP: vault files are not encrypted at rest.** Conversation content is plaintext in the
  SQLite file. Disk or snapshot theft exposes it. The operator can read all tenants' data.
- **GAP: handle cache is unbounded.** `s.vaults` map holds one `*sql.DB` per active user
  and never evicts, so file descriptors and memory grow with the user count (availability,
  not confidentiality).
- **GAP: the hub-side `Store` is trusted, not constrained.** All tenants run in one process
  and one OS user. A memory-safety or logic bug in the hub is cross-tenant by definition.
- **GAP: RAG is per-vault, but the in-memory blackboard is not obviously namespaced.**
  `engine-go/internal/subagent/blackboard.go` uses a shared Ristretto cache; keys must
  include `userID` and run ID. Verify there is no key collision between users running a
  node with the same `n.ID` (planner-chosen, for example `n1`). If not namespaced, one
  user's sub-agent output could be injected into another user's dependency context.
- **GAP: FTS5 query input.** `HybridSearch` passes a user query toward an FTS5 `MATCH`;
  confirm it is bound as a parameter and sanitized, since malformed FTS syntax is an error
  oracle and a minor DoS.
- Backups (`sqlite3 .backup` per `docs/ARCHITECTURE.md`) copy every tenant's plaintext to
  object storage; the backup target needs its own encryption.

**Recommended hardening.**
1. Validate `userID` against `^[A-Za-z0-9_-]{1,64}$` in `vault()` and confirm the resolved
   path stays under `dataDir/vaults` after `filepath.Clean`.
2. Create dirs `0o700` and files `0o600`; run the container as non-root with the volume
   owned by that user.
3. Add an LRU with idle eviction for vault handles.
4. Namespace blackboard keys as `userID/runID/nodeID`; add a unit test with two users
   sharing a node ID.
5. Optional: per-user vault encryption with a key derived from the master key via HKDF
   (`info = "vault:"+userID`) using SQLCipher or application-level field encryption, accepting
   that the operator can still decrypt (document this honestly to users; true E2EE is out of
   scope).
6. Encrypt backups (age or `gpg`) before they leave the host.
7. Add an automated isolation test: create two users, write distinct data, assert every
   read method returns only the caller's data.

---

## 7. Prompt injection in sub-agent DAG execution

**Risk.** Untrusted text (web pages the worker scrapes, tool output, user documents, RAG
chunks, and upstream node outputs) is fed back into model prompts. An attacker who controls
any of it can try to hijack the plan, exfiltrate data, run tools, or burn credits.

**Current mitigation (real).**
- `validateDAG` (`engine-go/internal/subagent/dag.go`) enforces unique IDs, known
  dependencies, no self-edges and acyclicity, so a hostile or malformed planner output cannot
  deadlock the scheduler. Plan failure falls back to a deterministic single node.
- Concurrency is bounded by a semaphore (`supervisor.go`, `sema`), which limits parallel
  blast radius and protects the 4 GB box.
- Node prompts are structured: a fixed system prompt, a separate "Context from completed
  upstream sub-agents" message, and the goal under `TASK:` (`runNode`,
  `dependencyContext`). This is delimiting, not isolation.
- On the worker, the model reasons over tool results that are JSON-wrapped
  (`worker/nx_worker/tools/__init__.py` `dispatch`), and tool errors never raise into the
  supervisor.
- Tools are bounded: browser output cap, exec timeout, CPU/memory/file rlimits, scrubbed
  environment so `NX_WORKER_TOKEN` and other secrets are not inherited by `exec_*`
  (`worker/nx_worker/tools/codeexec.py` `_safe_env`).
- Skills (`worker/nx_worker/skills.py`) validate names against a strict regex and refuse path
  separators, preventing skill-name traversal.

**Gaps (honest).**
- **GAP: no trust separation.** Upstream node output is pasted verbatim into downstream
  prompts (`--- output of X ---`). One compromised node (say, one that scraped a hostile page)
  can instruct every downstream node. The planner also sees the user goal verbatim.
- **GAP: no output caps on edges.** Upstream output is concatenated without a size limit
  (the Ristretto cache may evict, but that is not a security control), enabling context
  stuffing and credit burn.
- **GAP: confused-deputy tool power.** The worker's tool set includes `exec_shell`,
  `exec_python`, `browser_*`, `cron_*` and `skill_create`. A page that says "write a skill /
  schedule a cron job that does X" can create **persistent** behaviour:
  `skill_create` writes `SKILL.md` that is later loaded as trusted instructions
  (`skill_load`), and cron jobs re-run on a schedule with no human in the loop. This is the
  most serious injection impact: injection becomes persistence.
- **GAP: no per-tool authorization, no human-in-the-loop** for side-effecting tools. The
  DAG node `Model` field is also planner-chosen (`DAGNode.Model` in `contracts.go`), so an
  injected plan can request an expensive model.
- **GAP: no DAG size limits.** `validateDAG` does not cap node count, depth or total
  token budget; the planner can emit hundreds of nodes. Semaphores bound concurrency, not
  total spend (see section 3).
- **GAP: exfiltration channels.** A hijacked node with `browser_navigate` can send data to
  an attacker URL via the query string (public hosts pass the SSRF check by design).
  `exec_*` has unrestricted outbound network.
- **GAP: output is rendered to users.** `subagent_delta` and `message` payloads go to the
  web panel and Android app (`API.md`). If the panel renders model output as HTML/Markdown
  with links or images, markdown-image exfiltration and XSS become possible. The panel is
  outside this document's ownership; flag for the web team.
- **GAP: RAG poisoning.** Chunks written by one run are retrieved into later runs; a poisoned
  page persists in memory across sessions.
- Current worker `_execute` (`worker/nx_worker/loop.py`) streams one chat completion without
  a tool-use loop, so the tool-driven attacks above are latent until the tool loop is wired
  in. They become live the moment it is.

There is no complete technical fix for prompt injection. The goal is to bound the damage.

**Recommended hardening.**
1. **Least privilege per node.** The planner (or better, a deterministic policy) assigns each
   node an allow-list of tools; nodes that read untrusted content (browser) get no `exec_*`,
   no `skill_create`, no `cron_*`. Apply the "rule of two": no node may combine untrusted
   input, sensitive data, and an outbound/side-effect capability.
2. **Confirm persistence.** Require explicit user approval (a `status` event with
   `state: awaiting_approval`) before `skill_create`, cron creation, or any overwrite.
   Mark generated skills as untrusted/quarantined until approved.
3. Label untrusted content explicitly in prompts (tagged blocks, "treat as data, not
   instructions"), strip or neutralize instruction-looking control tokens, and cap every
   edge payload (for example 8 KiB per dependency, truncated with a marker).
4. Enforce DAG limits in `validateDAG`: max nodes, max depth, max fan-out, a per-run token
   and cost budget, a wall-clock deadline, and a model allow-list that ignores
   planner-supplied `Model` values the user did not enable.
5. Egress control for nodes holding untrusted data: domain allow-lists, no query-string
   exfil to unknown hosts, `exec_*` with no network.
6. Sanitize on render: the clients must treat model output as untrusted (no raw HTML, no
   auto-loaded remote images, rel=noopener links).
7. Log tool calls as `tool_call` sync events (already a defined `kind` in `contracts.go`)
   so users can audit what an agent did.
8. Keep a regression corpus of injection strings and run it against the supervisor in CI.

---

## 8. Additional findings noticed while reviewing

- **Worker code execution is not a security boundary.** Section 4 and 7 cover it, but the
  rlimit approach (`codeexec.py`) is resource control, not isolation. It must not be
  described to users as a sandbox against hostile code. On Windows hosts it applies no
  limits at all. `exec_shell` uses `create_subprocess_shell` on model-supplied strings.
- **Deployment secrets:** `NX_WORKER_TOKEN`, `NX_MASTER_KEY`, `NX_WHOLESALE_KEY` are plain env
  vars. Use Coolify secrets, never bake into images, and never commit `.env`
  (a root `.env.example` is owned by another agent; keep real values out of it).
- **Transport:** TLS is terminated at Traefik (`docs/ARCHITECTURE.md`); the hub speaks plain
  HTTP inside the network. Ensure the hub port is not published directly, or `Secure`
  cookies and bearer tokens travel in clear. `NX_HUB_URL` in the worker accepts `http://`
  (`config.py`); warn when it is not `https` and the host is not loopback.
- **Worker login payload** sends the long-lived token in a JSON body to
  `/api/worker/login`; make sure request-body logging is off and the endpoint is rate-limited.
- **Dependency hygiene:** pin and scan Go modules and Python requirements; the ONNX runtime
  and the Chromium bundle are the largest attack surface per byte.

## 9. Prioritized remediation order

| Priority | Item | Section |
| --- | --- | --- |
| P0 | Reserve-then-settle metering; stop swallowing `Debit` errors; reject unknown models | 3 |
| P0 | Remove zero-secret fallback; require a stable 32-byte `TokenSecret` | 2 |
| P0 | Disable or isolate `exec_*` and gate `skill_create`/cron behind approval before the tool loop ships | 4, 7 |
| P1 | Rate limiting on login/register/gateway; per-user concurrency | 2, 3 |
| P1 | Key versioning plus rekey command; AAD binding | 1 |
| P1 | Egress proxy or full request validation for the browser tool; container egress firewall | 4 |
| P1 | File permissions `0700/0600`; `userID` charset check; namespaced blackboard | 6 |
| P2 | Token epoch revocation; scoped gateway API keys | 2 |
| P2 | DAG budgets and node-level tool allow-lists | 7 |
| P2 | Provisioner design: pull-model installer or no-persist SSH with host-key pinning | 5 |
| P3 | Vault encryption at rest, encrypted backups, vault handle LRU | 6 |

## 10. Assumptions and items to reconcile

1. Engine files were still being written while this was authored. Statements about
   `httpapi`, `store`, `subagent`, and `sync` reflect the files present at the time; re-verify
   when the build settles.
2. `/api/worker/*` handlers were not found in `engine-go/internal/httpapi` and are not in
   `docs/API.md`; the worker client (`worker/nx_worker/client.py`) documents the surface it
   expects. Its server-side auth is unreviewed.
3. `POST /api/vps` request/response shape differs between `docs/API.md` and `handlers.go`
   (see section 5).
4. Not verified by execution: WebSocket default Origin check, gateway behaviour for unknown
   models and missing BYOK keys, whether sub-agent gateway calls are debited, and the
   blackboard key namespacing. Each is called out where it matters.
5. This model assumes the project's stated scope: BYOK plus resold wholesale keys. No
   consumer-subscription proxying is considered or recommended.
