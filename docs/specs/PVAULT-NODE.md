# Private Vault on a server: link frames + `synus-vaultd` (frozen v1)

Implementers: hub (`linkhub`, sends/receives `pv.*`), node link (`link/internal/link`, forwards to vaultd), `synus-vaultd` (`link/cmd/synus-vaultd`, `link/internal/vaultd/*`), Python (`agent/agent/vault_backend.py` `SynusBrokerBackend`). Crypto formats: `PVAULT-CRYPTO.md`. Hub REST: `PVAULT-API.md`.

## 0. Processes and users

| Process | Unix user | Role |
|---|---|---|
| `synus-link` | `synus-link` (existing, owns `/var/lib/synus-link` 0700) | hub websocket; relays `pv.*` frames to vaultd; never holds vault keys |
| `synus-vaultd` | `synus-vault` (new, system user, nologin, own group; NOT a member of `synus`/`synus-link` groups) | owns `/var/lib/synus-vault`; holds the vault X25519 key, item keys, records; does CDP fill, http, session ops |
| agent (Hermes) | `synus` (existing) | only talks to `/run/synus/vault.sock` |

Systemd `synus-vaultd.service`: `User=synus-vault`, `RuntimeDirectory=synus` is shared, so use `RuntimeDirectory=synus-vault` plus a root-owned `/run/synus` created by `tmpfiles.d` (0755 root) and the socket path `/run/synus/vault.sock`; `ProtectSystem=strict`, `ReadWritePaths=/var/lib/synus-vault`, `NoNewPrivileges=yes`, `PrivateTmp=yes`, `CapabilityBoundingSet=` (empty), `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6` (http op), `IPAddressDeny` is NOT used (http op needs egress; SSRF guard is in code). The agent unit gets `InaccessiblePaths=/var/lib/synus-vault`. Installer config `/etc/synus/vaultd.json` (root:root 0644): `{"agent_uid":N,"link_uid":N,"cdp_ports":[9222]}` (an old `agent_exe_allow` key is ignored). The unit holds NO capabilities (`CapabilityBoundingSet=` and `AmbientCapabilities=` empty).

## 1. Hub <-> link frames

Envelope identical to the existing one (`link/internal/link/protocol.go` `Frame{id,type,data}`); hub-to-node frames are answered by the node with a **`pv.ack`** carrying the frame id as `ref_id` (same role as `ack`; `ack` is only used for frames the node cannot parse). Node advertises capability `"pvault"` in `hello.caps`; hub sends no `pv.*` frame without it. Handlers run on the ordered store worker (`enqueueStore`) so put/delete/roster apply in arrival order. All fields are URL-safe base64 unless noted.

### Hub to node

| `type` | `data` | Notes |
|---|---|---|
| `pv.roster` | `{"roster":"<canonical string>","sig":B64,"sign_pub":B64}` | node verifies (PVAULT-CRYPTO 6); pins `sign_pub` + `user_id` on first; requires its own `vault_pub` listed with a matching `fp`; `ts` rollback refused |
| `pv.inbox_pub` | `{"inbox_pub":B64}` | convenience copy only; node MUST take `inbox_pub` from the verified roster and ignore this frame if different |
| `pv.put` | `{"user_id","item_id","version":N,"type","ct":B64,"sealed_ik":B64,"blind_site?","sites?":[B64]}` | node: roster present, `user_id` equals pinned, `version` > stored (or equal with identical ct), open `sealed_ik` with vault sk, open `ct` with AAD `pv1\|item\|U\|I\|T\|N`, validate payload shape, re-seal record at rest (section 4). `sealed_ik` may be empty on a content-only update (IK already stored); then `version` > stored required |
| `pv.delete` | `{"user_id","item_id","version":N}` | removes record + any cached session; idempotent |
| `pv.session_sync` | `{"origin_blind":B64,"from_node","captured_at":unix,"sealed":B64}` | `sealed = crypto_box_seal(JSON{"origin":"https://...","storage_state":{...}}, this vault_pub)` made by a sibling vaultd (the object form carries the origin; a bare storage_state JSON from an older sibling is accepted and its origin taken from `storage_state.origins[0].origin`, else the session is stored with an unknown origin). When an origin is known its `SHA-256("pv1|site|"||origin)` must equal `origin_blind`, else `payload_invalid`; node checks `from_node` is in the roster, stores `sessions/<origin_blind>.rec` unless local `captured_at` is newer |
| `pv.recover` | `{"action":"set_pin"\|"start"\|"poll"\|"cancel","recovery_id?","sealed_request?":B64,"node_wrap?":B64}` | section 6 |
| `pv.sites` | `{"sites":[{"origin_blind":B64,"single_session":true,"owner_node":"n_2","owner_name":"vps-2"}]}` | the user's single-session site rules, replacing the node's whole table (stored in `sites.json`, not secret). `origin_blind` is the node origin hash of section 3.5; the hub never learns the origin. Sent after a `pv.state` when the hub has rules (or the node reports stale ones) and whenever a rule changes |
| `pv.session_forget` | `{"origin_blind":B64}` | deletes the saved session of that origin hash (idempotent) and queues a fresh `pv.sessions` |

### Node to hub

| `type` | `data` | Notes |
|---|---|---|
| `pv.hello` | `{"vault_pub":B64,"fp":"AAAA-BBBB-...","vaultd_version","roster_ts":N}` | sent after each (re)connect and after vaultd starts; first-boot key creation. The user pins `fp` in the panel before it can enter a roster |
| `pv.state` | `{"items":[{"item_id","version"}],"roster_ts":N,"site_rules":n,"sessions":{"fresh":n,"expiring":n,"expired":n,"items":[{"origin_blind","status","captured_at"}]}}` | sent right after `pv.hello`; hub resends missing puts/roster and, when it has rules or `site_rules` is above 0, the whole `pv.sites` table; `sessions` is the health report of 3.6 (counts plus origin hashes with a status, no cookie data) |
| `pv.ack` | `{"ref_id","ok":bool,"error?","code?","item_id?","version?"}` | response to every hub `pv.*` frame; hub updates `pv_node_grants.state/applied_version/error` from it |
| `pv.inbox` | `{"id","sealed":B64}` | `sealed` per PVAULT-CRYPTO 7; `id` = node-chosen 22-char id (idempotent upsert); hub stores in `pv_inbox` |
| `pv.session_sync` | `{"origin_blind":B64,"to":[{"node_id","sealed":B64}],"captured_at"}` | hub fans out one `pv.session_sync` per recipient (only to nodes in the user's roster) |
| `pv.recover_result` | `{"recovery_id","status":"pending"\|"ready"\|"failed"\|"cancelled","ready_at?","attempts_left?","sealed_uvk?":B64,"code?"}` | section 6 |
| `pv.sessions` | `{"fresh":n,"expiring":n,"expired":n,"items":[{"origin_blind":B64,"status":"fresh"\|"expiring"\|"expired","captured_at":unix}]}` | session health (3.6): origin hashes and statuses only, never cookie names, values or origins. Replaces the hub's rows for this node. Sent with `pv.state` (`state.sessions`), right after a capture, a received sync, a forget or a session delete, and by the link every 5 minutes when something changed (and every 30 minutes regardless) |
| `pv.refresh_request` | `{"origin_blind":B64,"origin":"https://shop.example","label":"Shop"}` | an expired session whose login item has a password and `keep_alive` not false (3.6). Sent at most every 30 minutes per site by the link; only by the owner server of a single-session site. The hub checks `SHA-256("pv1\|site\|"\|\|origin)` equals `origin_blind`, then decides (rate limit, claim, server). `origin` and `label` reach the hub only here, to word the background task |

Error `code` values in `pv.ack`: `bad_request`, `roster_required`, `roster_invalid`, `roster_rollback`, `roster_mismatch` (node not listed / fp differs), `trust_conflict` (different `sign_pub`), `user_mismatch`, `version_stale`, `ik_open_failed`, `ct_open_failed`, `payload_invalid`, `too_large`, `storage_error`, `vaultd_unavailable`. `error` text is short and never contains secret material.

Link <-> vaultd plumbing: link forwards each `pv.*` frame to vaultd with the matching link-only op (section 3) and relays the answer as `pv.ack`. Outbound frames (`pv.inbox`, `pv.session_sync`, `pv.recover_result`) are queued by vaultd in `outbox/`; link polls `pull_outbox` every 2 s while connected and on `hello`, sends, then `ack_outbox`.

## 2. Unix socket protocol

* Path `/run/synus/vault.sock`, mode 0660 `synus-vault:synus` group where the group is the **agent** group (created by installer: `synus-agent-vault`, members `synus` and `synus-link`); dir `/run/synus` 0755 root. Every accepted connection is checked with `SO_PEERCRED` (reuse `link/internal/delegate/peercred_linux.go` `peerUID`) against an allowlist of {`agent_uid`, `link_uid`, `0`}; others are closed without a reply. The uid decides the op set (section 3). `unauthorized_peer` is returned when an allowed uid calls an op outside its set.
* Framing: `uint32` big-endian length, then that many bytes of UTF-8 JSON. Max request 8 MiB, max response 8 MiB (`too_large`). Connection is sequential request/response; idle timeout 60 s; read of a frame body must finish in 10 s.
* Request `{"v":1,"id":"<client id>","op":"<name>","args":{...}}`
* Response `{"v":1,"id":"<same>","ok":true,"result":{...}}` or `{"v":1,"id":"<same>","ok":false,"error":{"code":"...","message":"..."}}`. `message` is short, human, never contains secret values, never echoes arguments that may hold values.
* Peer pid is captured too (`SO_PEERCRED.Pid`) for `exec_env` exe check and audit.

### Common error codes
`bad_request`, `unauthorized_peer`, `not_found` (label unknown), `ambiguous_label` (two items match; use `item_id`), `site_owned_elsewhere` (single-session site used from another server, 3.7; the response error carries `data:{"owner":"<server name>","owner_id":"<node id>"}`), `origin_mismatch`, `host_not_allowed`, `field_not_found`, `no_target` (cdp_url not loopback or target_id not found), `cdp_error`, `approval_required`, `approval_invalid`, `rate_limited` (60 ops/min per uid, 10 fill/min), `too_large`, `timeout`, `internal`.

## 3. Operations

`item` selector everywhere = `{"item":"<label or id>"}` (label compared case-insensitively against the label inside the record; id = `item_id`). Field names: login `username`, `password`, `totp`, `url`, `notes`; env `value`, `notes`.

| op | Peers | args | result |
|---|---|---|---|
| `status` | agent, link, root | `{}` | `{"version","initialized":bool,"user_id?","items":n,"roster_ts":N,"vault_pub_fp":"..."}` |
| `list` | agent, link | `{"type?":"login"\|"env"\|"note"\|"session"}` | `{"items":[{"item_id","type","label","fields":["username","password","totp"],"origins":[..],"allowed_hosts":[..],"node_pending":bool,"has_session":bool}]}` labels and field NAMES only, never values or note bodies |
| `fill` | agent | `{"item","cdp_url":"http://127.0.0.1:9222","target_id":"<CDP targetId>","fields":[{"field":"username","selector":"input[name=email]","clear":true},{"field":"password","selector":"#pw"}],"submit":null\|"selector or key:Enter"}` | `{"origin":"https://shop.example","filled":[{"field":"username","selector":"...","ok":true}],"submitted":bool}` |
| `totp_fill` | agent | `{"item","cdp_url","target_id","selector","submit?":...}` | `{"origin","filled":true,"valid_for_s":n}` (never the code) |
| `http` | agent | `{"method":"GET","url":"https://api.shop.example/orders","headers":{"Authorization":"Bearer {{vault:Shop API.value}}"},"body":"...","body_b64?":"...","timeout_ms":15000,"max_response_bytes":1048576,"follow_redirects":false}` | `{"status":200,"headers":{...},"body":"...","body_b64?":"...","truncated":bool,"redacted":n}` |
| `exec_env` | CLI only | `{"labels":["Shop API"],"approval_token":"<tok>","argv_sha256":"<hex>"}` | `{"env":{"OPENAI_API_KEY":"sk-...","SYNUS_SECRET_SHOP_USERNAME":"bob"}}` (the ONLY op that returns values) |
| `save_login` | agent | `{"origin":"https://shop.example","username":"bob","password":"...","label?":"Shop"}` | `{"pending_id":"p_...","queued_to_inbox":true}` |
| `session_capture` | agent | `{"cdp_url","target_id","origin"}` | `{"origin","captured_at","cookies":n,"origins":n,"synced_to":["n_2","n_3"]}` |
| `session_apply` | agent | `{"cdp_url","target_id","origin"}` | `{"applied":bool,"cookies":n,"age_s":n,"stale?":bool}` |
| `session_status` | agent | `{"origin?"}` | `{"sessions":[{"origin","captured_at","age_s","status":"fresh"|"expiring"|"expired","expires_at":unix|0,"single_session":bool,"owner?":"vps-2","owned_elsewhere?":bool}]}` (3.6, 3.7; no cookie data) |
| `pv_put` `pv_delete` `pv_roster` `pv_session_sync` `pv_recover` `pv_sites` `pv_session_forget` | link | same `data` as the frames | same as `pv.ack` fields |
| `pv_health` | link | `{}` | `{"sessions":{fresh,expiring,expired,items:[{origin_blind,status,captured_at}]},"refresh":[{"origin_blind","origin","label"}]}`: what the link reports (`pv.sessions`) and asks (`pv.refresh_request`) every 5 minutes (3.6) |
| `pull_outbox` / `ack_outbox` | link | `{"max":50}` / `{"ids":[..]}` | `{"frames":[{"outbox_id","type","data"}]}` / `{}` |
| `identity` | link, root | `{}` | `{"vault_pub":B64,"fp"}` (for `pv.hello`) |
| `approval_issue` | link | `{"labels":[..],"argv_sha256":"<hex>","ttl_s":300}` | `{"approval_token":"<B64 32B>"}` single use, bound to labels+argv hash, issued only after the user approves the exact command in the existing approval flow |
| `wipe` | link, root | `{}` | `{}` removes all records/state (host uninstall) |

### 3.1 `fill` rules
1. `cdp_url` host must resolve to loopback (`127.0.0.1`, `[::1]`, `localhost`) and port in `cdp_ports`; else `no_target`. vaultd connects itself (WebSocket to CDP `webSocketDebuggerUrl`) and attaches to `target_id`.
2. Read the top frame's `location.origin` via CDP **at fill time** (after attach, immediately before typing) and normalise (PVAULT-CRYPTO 0). It must equal one of the item's `origins[]` exactly, else `origin_mismatch` and nothing is typed. Cross-origin iframes are never filled; the selector is resolved in the top frame only.
3. Type with `Input.insertText` after `DOM.focus` (no `Runtime.evaluate` carrying the value; no value in any CDP log line). `clear:true` selects existing text first.
4. Result and logs carry field names and selectors only. A selector that does not match returns `field_not_found` for that entry (`ok:false`), others continue.
5. vaultd returns no values, so the Python backend has nothing to register with its redactor; it only passes labels and field names on. DOM text is never served through vaultd in v1.

### 3.2 `http` rules
* Placeholder grammar: `{{vault:<label>.<field>}}`, label = item label (any chars except `}`), field = text after the LAST dot. Allowed in `url`, header values, `body`. Header names and method cannot contain placeholders.
* Every referenced item must have the request URL host matching its `allowed_hosts` (lowercase; `*.x.com` matches subdomains of `x.com` but not `x.com`; exact IP literal only if listed). Else `host_not_allowed`. `login` and `env` items both carry `allowed_hosts` (empty = never allowed). Scheme must be `https`. Ports other than 443 refused unless the allowed host entry is `host:port`.
* SSRF guard: resolve DNS, refuse loopback/private/link-local/CGNAT/metadata (`169.254.169.254`) addresses; connect to the resolved IP; no redirects unless `follow_redirects:true`, then max 3 and only to hosts also allowed.
* Request/response caps: body 1 MiB, response `max_response_bytes` <= 1 MiB, timeout <= 30 s.
* **Redaction contract (response side):** after the call, every substituted secret value (raw, URL-encoded, base64 std/url, hex, JSON-escaped, and the TOTP code if used) found in response headers or body is replaced with `«vault:<label>.<field>»`; `redacted` = count of replacements. Response headers `Set-Cookie`, `Authorization`, `Proxy-Authenticate` are dropped. Error messages never include the request URL query or headers.
* Same masking runs on any error text produced by the HTTP client.

### 3.3 `exec_env` and `synus-secrets`
`synus-secrets run --label X -- cmd args...` is the only intended caller. vaultd accepts the call only if (a) peer uid is `agent_uid`, (b) `approval_token` is valid for exactly these labels and `argv_sha256`, unused and unexpired (consumed on use). The CLI sets env for the child and pipes child stdout/stderr through a filter replacing each value (and variants as in `http`) with `«vault:label.field»`. Without a token: `approval_required` (the CLI then asks link, which raises the approval card showing the exact command and labels, then calls `approval_issue`).

**Caller attestation (decision).** An earlier draft also required `readlink /proc/<pid>/exe` to be the `synus-link` binary. Reading another user's exe link needs `CAP_SYS_PTRACE`, so that check is dropped and the unit has no capabilities. What binds a call now: the kernel-attested `SO_PEERCRED` uid, plus a single-use token that only `synus-link` can mint (`approval_issue`, link uid only) after the user approved the exact command and labels in chat, bound to `labels` and `argv_sha256`, 5 min default TTL, consumed even by a failed attempt. Residual risk (accepted): the agent user can itself ask link for an approval (the user still sees the exact command on the card) and then call `exec_env` directly, so values reach that process instead of the output filter; the approved command is what the user vetted, but a compromised agent could also read the values. A setgid `synus-secrets` was considered and rejected (the agent unit runs with `NoNewPrivileges`, so setgid exec has no effect).

**Approval path.** `synus-secrets run` gets `approval_required`, then asks `synus-link` over the delegation socket (`/run/synus-link/link.sock`, op `secret_run`, agent uid only) with labels, `argv_sha256` and the command. Link raises an `approval_request` card (kind `secret_run`, choices once/session/always/deny, shows the exact command and the labels), and on approve calls vaultd `approval_issue` and returns the token to the CLI, which retries `exec_env`. `session` is remembered in memory until link restarts; `always` is remembered on disk per (label set, argv hash). Deny exits 4.

### 3.4 `save_login`
Never returns the password. vaultd stores a node-local pending record `pending/<id>.rec` (usable via `list`/`fill` as `node_pending:true`, scoped to this node) and queues `pv.inbox` with `{type:"save_login",payload:{origin,username,password,label}}` sealed to the roster `inbox_pub` (`roster_required` if none yet; the pending record is still created and sealed to inbox later when a roster arrives). Pending records older than 30 days are deleted.

### 3.5 Sessions
`session_capture`: attach as in `fill` (origin check first). Collect cookies via `Storage.getCookies` filtered to the origin's registrable-domain scope and localStorage via `Runtime.evaluate` (reading only; no secret echo), build Playwright `storage_state`, store as `sessions/<origin_blind>.rec`, queue `pv.inbox {type:"session"}` and one `pv.session_sync` entry per sibling node in the roster. `session_apply`: attach, origin must match, set cookies (`Network.setCookies`), set localStorage on a `Page.addScriptToEvaluateOnNewDocument` for that origin only; refuse if `age_s` > 30 days (`stale`). `origin_blind` = `blind_site` (needs the user's BK, which nodes do not have) is therefore replaced on nodes by `B64(SHA-256("pv1|site|" || normOrigin))` for node-local file naming only; hub never sees it.


### 3.6 Session health and background refresh
Each saved session gets a status computed by vaultd from its cookies: the **earliest expiry among auth-looking persistent cookies** (name contains sess, auth, token, sid, login, jwt, logged, remember, credential or identity, or is `li_at`, `c_user`, `xs`), or among **all** persistent cookies when none looks like auth. `expires <= now` is `expired`, under 24 h is `expiring`, else `fresh`. A session with only session cookies has no expiry: it is judged by age (`expiring` in the last 24 h before the 30 day limit that `session_apply` refuses, `expired` past it); any session captured more than 30 days ago is `expired`. The status is exposed in `session_status` (with `expires_at`, never cookie data) and, per origin hash, in `pv.state.sessions` and `pv.sessions`.

Refresh: when a session is `expired`, a login item (`type:"login"`) for that origin has a non-empty `password`, and its payload `keep_alive` is not `false` (new boolean, default true), the link sends `pv.refresh_request` (at most every 30 minutes per site). The hub starts ONE low-key task on the owner server (below) with the fixed goal `Refresh the saved login for <label>: open <origin>, use browser_vault fill (and enter_code if 2FA), confirm logged in, then finish`, at most once per site per 6 hours, never while a fleet claim `site-label:<label>` is held (a lane declaring `resources:["site-label:<label>"]`, or another refresh), holding that claim itself while it runs. The attempt counts even when it fails; failures put "We couldn't refresh your login for X - open it once yourself." in the server's **Vault logins** chat and show in the Sessions tab. The browser's **Refresh now** button uses the same hub path (`POST /api/pvault/sessions/refresh`, PVAULT-API 13).

### 3.7 Single-session sites
Login and session payloads may carry `single_session: true` (the site logs other devices out) and `owner_node: "<server id>"`. The browser tells the hub (`PUT /api/pvault/sites/{blind}`), the hub sends every server the whole rule table as `pv.sites`, with the owner's display name. On a server that is NOT the owner, `fill`, `totp_fill` and `session_apply` for that origin (checked on the live page origin, before anything is typed) fail with `site_owned_elsewhere` and `data.owner`. Hermes turns that into a message telling the model to hand that part of the task to the owner with `synus-delegate --target <owner id> "<goal>"` (the cloud agent: `run_on_server`), and `session_status` shows `owned_elsewhere`. `session_capture` is never refused, and a non-owner never asks for a refresh. A server that cannot tell its own id (no roster yet) refuses nothing.

## 4. Store layout

Root `/var/lib/synus-vault` (0700 `synus-vault:synus-vault`; vaultd refuses to start if mode/owner differ or if it is a symlink).

```
vault.key                32 random bytes node data key, 0600 (preferred: systemd LoadCredential; file fallback created on first start with O_EXCL)
identity.json            {"v":1,"x25519_sk":B64,"x25519_pk":B64}  sealed with vault.key (pv1 blob, AAD "pv1|node|identity")
trust.json               {"v":1,"user_id","sign_pub","roster":"<canonical>","roster_sig","roster_ts"}
items/<item_id>.rec      pv1 blob, key = vault.key, AAD "pv1|node|U|I|N"; plaintext JSON {"type","version","ct":B64,"ik":B64,"blind_site","sites":[...]}
pending/<id>.rec         same blob scheme, plaintext {"origin","username","password","label","created_at"}
sessions/<site>.rec      blob, plaintext {"origin","storage_state","captured_at","from_node"}
sites.json               {"v":1,"sites":[{"origin_blind","single_session":true,"owner_node","owner_name"}]} single-session rules from `pv.sites`; plain 0600, no secrets (a forged rule can only refuse local use of a site)
outbox/<ulid>.json       queued outbound frames (already sealed to other parties)
recovery.json            {"pin_hash":"argon2id...","attempts_left":5,"requests":{...}}  sealed with vault.key
audit.log                JSONL: ts, op, uid, pid, item_id, label, origin/host, ok, code. NEVER values.
```

Writes: temp + fsync + rename (`link/internal/fsutil.WriteFileAtomic`, 0600). Decrypted IK and values live only in process memory for the duration of an op and are zeroed after. `ct` stays stored as received so a re-grant never needs the browser. Max 500 items, 256 KiB record (1 MiB for sessions). Uninstall (`wipe`) shreds by overwrite-then-unlink.

## 5. Redaction contract (Python side)

* `vault_backend.py` returns to the LLM only: labels, field names, `filled/ok` flags, vaultd-redacted http bodies, exit codes.
* `agent/agent/redact.py` treats `/var/lib/synus-vault/**`, `secrets/` dirs and `env.json` as secret files (done).
* Golden test: for fixtures with distinct sentinel secrets, no tool result, log line, or trace contains the sentinel (raw or encoded).

## 6. Server recovery (phase 7; frames defined now)

`pv.recover` actions, all inside the node's own clock/PIN domain:

| action | `data` | node behaviour | `pv.recover_result` |
|---|---|---|---|
| `set_pin` | `{"sealed_request":B64}` = `crypto_box_seal(JSON{"pin":"<10+ digits>"}, vault_pub)` | stores argon2id hash (mem 64 MiB ops 3), resets attempts to 5 | `{status:"ready"}` or `failed` with `code:"pin_weak"` |
| `start` | `{"recovery_id","sealed_request":B64,"node_wrap":B64}` where request = `{pin,eph_pub,device_spki,recovery_id}` and `node_wrap` = the `kind:"node"` keywrap `wrapped_uvk` | verifies roster-pinned context, checks PIN (decrement attempts on wrong; 0 -> `failed`, `code:"locked"`), records `ready_at = local_now + 24h` | `{status:"pending", ready_at, attempts_left}` |
| `poll` | `{"recovery_id"}` | after `ready_at` on the node clock: opens `node_wrap` -> UVK, answers `sealed_uvk = crypto_box_seal(UVK, eph_pub)` from the stored request (never from hub-supplied input), then forgets the request | `{status:"ready", sealed_uvk}` |
| `cancel` | `{"recovery_id"}` | deletes the pending request | `{status:"cancelled"}` |

Hub cannot shorten the delay or read the PIN; `ready_at` shown by the hub is advisory.

## 7. Test checklist for implementers
Peer allowlist (wrong uid closed, wrong op set), frame length limits, `fill` origin mismatch types nothing, `http` host/SSRF/redirect/redaction variants, `exec_env` without token / reused token / wrong argv hash / wrong exe, roster rollback and `sign_pub` conflict, `pv.put` stale version and tampered `ct`/AAD, record at-rest tamper, restart persistence, outbox redelivery, store permissions refusal, golden "no secret in results" test, PVAULT-CRYPTO vectors.
