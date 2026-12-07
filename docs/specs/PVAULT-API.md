# Private Vault + account security: hub REST spec (frozen v1)

> **Amendment 2026-12-07 (design decision): a valid login session opens the vault.** Sections 4.2 to 5 describe the original zero-knowledge gate (open window, idle lock, lockout, re-verification). That gate is **removed**: there is no unlock step, no passphrase prompt, no idle lock, no 10 minute window and no Lock button, on any browser. The hub keeps each user's vault key sealed under its master key (section 14, "Hub wrap") and hands it to that user's own signed-in browser. Consequences, stated plainly: the vault is **no longer zero-knowledge towards the hub operator** (anyone holding the database and `SYNUS_MASTER_KEY` can open a user's vault; items are still encrypted at rest and per item). What still applies: `cookie_required`, CSRF, `not_initialized`, rate limits and the per-user isolation of every route. `403 vault_closed` and `423 vault_locked` are never returned by the hub any more (except `vault_closed` on `POST /recovery/start`, which still needs a fresh enroll proof). `GET /state` always reports `lock_state:"ok"`, `open_until` far in the future (year 2100) and `idle_lock_s:0`; `strict` is stored but ignored. The handshake, reverify and lock endpoints stay for compatibility; a failed handshake still revokes the user's sessions and emails an alert, but no longer blocks anything afterwards. The sections below are kept as the history of the wire formats.

Hub builders implement; browser builders consume. Crypto byte formats are in `PVAULT-CRYPTO.md` (all binary fields below are URL-safe base64, no padding, called `B64`).

## 0. Conventions (match the existing API, `engine-go/internal/httpapi/api.go`, `docs/SYNUS-API.md`)

* JSON in/out, UTF-8, `Content-Type: application/json`. Timestamps are unix seconds (ints).
* Auth: existing `s.auth` middleware (HttpOnly `synus_session` cookie, or `Authorization: Bearer` for scripts). **Cookie-authenticated state-changing requests (POST/PUT/PATCH/DELETE) must carry `X-Synus-CSRF: 1`**, no `Sec-Fetch-Site: cross-site|same-site`, and `Origin` (if sent) equal to `Host`; otherwise `403 csrf_rejected` (done by `s.auth`; pvault routes just register behind it). Pvault endpoints refuse Bearer tokens with `403 cookie_required` (vault must only be driven by a browser session: handshake binds to the session id).
* Errors, same shape as everywhere: `{"error":{"code":"snake_case","message":"human text"}}` plus the matching HTTP status; extra machine fields may sit inside `error` (e.g. `current_version`). Use `writeErrCode`.
* Registration: `registerPVault(mux)` in `httpapi/pvault.go`, `registerAccountSecurity(mux)` in `httpapi/account_security.go`; stores behind `contracts/store_pvault.go` interfaces (SQLite lazily-created, Postgres migrations 013/014).
* Gating terms (historic, see the amendment above): **open** used to mean a valid `pv_session_open` row; now every valid cookie session of an initialised vault is open. **locked** (`pv_state.lock_state='reverify'`) is still recorded after a failed handshake but gates nothing.

### Common errors

| HTTP | code | When |
|---|---|---|
| 423 | `vault_locked` | `lock_state='reverify'`: every `/api/pvault/*` route except `GET /state`, `/reverify/*`, `/recovery/*` |
| 403 | `vault_closed` | endpoint needs **open** and the session is not open (client runs a handshake) |
| 404 | `not_initialized` | no `pv_state` row (before `/setup`) for routes that need it |
| 409 | `version_conflict` | item upsert version mismatch (`error.current_version`) |
| 429 | `rate_limited` | see limits; `Retry-After` header |
| 503 | `mailer_unavailable` | `SYNUS_SMTP_URL` not set and the route needs email |
| 400 | `invalid_request` | bad base64, sizes, ids, params below floors |

## 1. Vault state and setup

| Method + path | Auth gate | Body | Response |
|---|---|---|---|
| `GET /api/pvault/state` | session (works while locked) | n/a | `{"initialized":bool,"lock_state":"ok"\|"reverify","strict":bool,"open_until":unix\|null,"enroll_until":unix\|null,"sign_pub":B64\|null,"inbox_pub":B64\|null,"devices":n,"keywraps":n,"has_email":bool,"has_2fa":bool,"mailer":bool,"recovery_pending":bool,"idle_lock_s":900}` |
| `POST /api/pvault/setup` | session; 409 `already_initialized` | `{"sign_pub":B64,"inbox_pub":B64,"strict":false,"device":{"id":"<22ch>","name":"Chrome on Windows","pub_spki":B64},"keywrap":{"id":"<22ch>","kind":"passphrase","params":{...},"wrapped_uvk":B64}}` | `201 {"device_id","keywrap_id"}`; also marks this session **open** for 10 min |
| `PUT /api/pvault/state` | open | `{"strict":bool}` (strict = passkey assertion required in handshake; requires >=1 passkey) | `{state}` |

`pub_spki` is the SPKI DER of an ECDSA P-256 public key (`crypto.subtle.exportKey("spki")`), exactly 91 bytes; reject otherwise. Param validation of wraps: passphrase params must satisfy the floor in PVAULT-CRYPTO 3.1 (`memlimit>=67108864`, `opslimit>=2`, `alg=argon2id13`, `salt` 16 B); `wrapped_uvk` length 41+32=73 bytes decoded.

## 2. Key wraps (gated: open)

| Method + path | Body | Response |
|---|---|---|
| `GET /api/pvault/keywraps` | n/a | `{"keywraps":[{"id","kind","label","params","wrapped_uvk","created_at"}]}`. Allowed with open scope `open` or `enroll` (see 7). Never returns device wraps (none exist at hub). |
| `POST /api/pvault/keywraps` | `{"id","kind":"passphrase"\|"passkey"\|"recovery"\|"node","label?","params","wrapped_uvk"}` | `201 {keywrap}`. `recovery`: replaces any existing one. `node`: max 2, node must belong to user, `params.fp` must equal the node's fingerprint. |
| `DELETE /api/pvault/keywraps/{id}` | n/a | `204`. `409 last_keywrap` if it would leave zero wraps of kinds passphrase/passkey/recovery. |

## 3. Items (ciphertext only)

Item JSON: `{"id","type":"env"\|"login"\|"note"\|"session"\|"connector_dek","version":n,"ct":B64,"wrapped_ik":B64,"size":n,"blind_site":B64\|null,"sites":[B64],"created_at","updated_at"}`. `ct` is the pv1 blob of the payload (PVAULT-CRYPTO 1, 4); `wrapped_ik` the pv1 blob of IK.

| Method + path | Gate | Notes |
|---|---|---|
| `GET /api/pvault/items?type=&since=` | open | list of full items (ciphertext included), excluding tombstones; `since` = unix, include tombstones changed after it as `{"id","deleted":true,"version"}` |
| `PUT /api/pvault/items/{id}` | open | body `{"type","version":N,"ct","wrapped_ik","blind_site?","sites?":[B64]}`. `N` = the version the client last saw (`0` to create). Success sets stored version to `N+1`, returns `200 {item}`. Mismatch: `409 version_conflict` with `error.current_version`. Caps: `ct` <= 64 KiB decoded (1 MiB for `session`), `wrapped_ik` exactly 73 B, type immutable after create, 500 items per user. For every node holding a grant for this item the hub enqueues `pv.put` (new ct, same sealed_ik) |
| `DELETE /api/pvault/items/{id}?version=N` | open | same version check; writes tombstone (kept 30 days), deletes grants/inbox rows, enqueues `pv.delete` to granted nodes; `204` |

Nodes receive items via `/node-grants` only; sealing targets the `vault_pub` of `GET /node-keys` after the user pinned its `fp`. Hub-side invariant checks it CAN do: id charset, base64, sizes, blob header byte `0x01`. It cannot check payload.

## 4. Devices and the open handshake

### 4.1 Devices
| Method + path | Gate | Body / response |
|---|---|---|
| `POST /api/pvault/devices` | open **or** enroll scope (new browser) | `{"id","name","pub_spki"}` -> `201 {device}`; max 10 active devices |
| `GET /api/pvault/devices` | session (works while open only; `403 vault_closed` otherwise) | `{"devices":[{"id","name","created_at","last_used_at","revoked_at"}],"current_device_id?"}` |
| `DELETE /api/pvault/devices/{id}` | open | revoke (sets `revoked_at`), invalidates its open sessions; cannot revoke the last active device without another way (always allowed: passphrase wrap exists) |

### 4.2 Handshake (open the vault for 10 minutes)

`POST /api/pvault/handshake/begin` body `{"device_id":"..."}` (or `{"device_id":null,"mode":"enroll"}` -> `422 use_enroll_flow`).
Hub creates a row and returns:

```json
{"handshake_id":"<22ch>","challenge":"<canonical JSON string>","expires_at":1760000030,"strict":false,"passkey_request":null}
```

The `challenge` string is the canonical JSON (keys sorted, no whitespace, UTF-8, ints) of:

```json
{"device_id":"<id>","exp":1760000030,"hid":"<handshake_id>","iat":1760000000,"nonce":"<B64 32 random bytes>","origin":"https://hub.example.com","sid":"<B64 SHA-256 of the session id (the JWT 'sid')>","user_id":"u_1","v":1}
```

`origin` = scheme + host the hub is served on (from `SYNUS_PUBLIC_URL` if set, else the request's `Origin`/`Host`; must equal what the browser sees as `location.origin`). `exp = iat + 30`.

Client MUST check: JSON parses, `device_id` is its own, `origin == location.origin`, `exp - iat <= 30`, `v == 1`; then signs **the exact UTF-8 bytes of the `challenge` string**:

`sig = ECDSA-P256-SHA256` via WebCrypto `subtle.sign({name:"ECDSA",hash:"SHA-256"}, deviceKey, bytes)`. WebCrypto already returns IEEE-P1363 **raw `r||s`, 64 bytes**; send `B64(sig)`. (Equivalent: signature over `SHA-256(canonical bytes)`.) Go verify: split into `r,s` (32 B big-endian each), `ecdsa.Verify(pub, sha256(challenge), r, s)`; reject DER, reject `len != 64`, reject high-S? (not required; do not normalise).

`POST /api/pvault/handshake/complete` body `{"handshake_id","device_id","sig":B64,"passkey_assertion?":{...}}`:

Checks, in order (all inside one DB transaction; single-use is an atomic `UPDATE pv_handshakes SET used_at=now WHERE id=? AND used_at IS NULL`):

| # | Check | On failure |
|---|---|---|
| 1 | row exists for this user | `404 handshake_unknown` (soft, no lockout; rate limited) |
| 2 | `now <= expires_at` (30 s, hub clock) and not used | `410 handshake_expired` (soft) |
| 3 | `sid` hash equals this request's session | **HARD** |
| 4 | request `Origin` header equals challenge `origin` | **HARD** |
| 5 | `device_id` equals row's and device is active (`revoked_at IS NULL`) | **HARD** |
| 6 | signature verifies against `pv_devices.pub_spki` over the stored challenge bytes (hub never rebuilds from client input) | **HARD** |
| 7 | strict mode: WebAuthn assertion valid for a registered passkey with `challenge = SHA-256(canonical bytes)` | **HARD** |
| 8 | atomic single-use | if already used: if `sig` hash equals the stored `sig_hash` and `now - used_at <= 5 s`: **idempotent replay**, return the same 200 body (no new open window); otherwise **HARD** |

Success `200`: `{"open_until":unix(now+600),"lock_state":"ok","device_id"}`; inserts/updates `pv_session_open(session_id, open_until, scope='open')`; updates `devices.last_used_at`.

**Hard failure** => in one transaction: `pv_state.lock_state='reverify'`, `lock_reason` set (`bad_signature`, `session_mismatch`, `origin_mismatch`, `device_mismatch`, `replay`, `passkey_failed`), revoke ALL user sessions (`accountstore` revoke), delete all `pv_session_open` rows, send alert email if a verified address exists (async, non-blocking), write audit row. Response to the caller: `423 vault_locked` (their session is already revoked, next request returns 401). Soft failures never lock.

### 4.3 Idle and expiry
* `open_until` is fixed (not sliding): 600 s after `complete`. Client re-handshakes (silently, no UI) when <60 s remain and the tab is active. Client-side idle auto-lock 15 min zeroes UVK (`state.idle_lock_s`).
* `POST /api/pvault/lock` (open) deletes the session's open row (user pressed Lock).

## 5. Re-verification after a lockout, and new-device enrollment

Both use a fresh login session (the old ones were revoked) plus a second proof.

| Method + path | Gate | Body | Response |
|---|---|---|---|
| `POST /api/pvault/reverify/send` | session; allowed while locked | `{"purpose":"reverify"\|"enroll","method":"email"\|"totp"\|"stepup"}` | `email`: sends a 6-digit code to the verified address -> `202 {"sent":true,"expires_in":600}` (`503 mailer_unavailable`, `409 no_verified_email`). `totp`: `202 {}` (nothing to send). `stepup`: `200 {"nonce":B64 32B,"expires_in":120}` (only when the account has neither verified email nor TOTP; else `409 stepup_not_allowed`) |
| `POST /api/pvault/reverify/verify` | same | `{"purpose","email_code?","totp_code?","backup_code?","stepup_sig?"}` | `200 {"ok":true,"lock_state":"ok","enroll_until?":unix}` |

Rules: if both email and TOTP are set, BOTH `email_code` and (`totp_code` or `backup_code`) are required. `stepup_sig` = PVAULT-CRYPTO section 8 over the nonce; with stepup, `GET /keywraps` under scope `enroll` returns only `passphrase` and `recovery` kinds. Success for `purpose=reverify` sets `lock_state='ok'` (session is NOT open: client then runs the normal handshake, using a registered device, or enrolls a new one). Success for `purpose=enroll` writes `pv_session_open(scope='enroll', open_until=now+600)` which permits only `GET /keywraps` and `POST /devices`. 5 wrong tries per code then the code dies.

## 6. Server-side recovery (phase 7, endpoints reserved now)

| Method + path | Gate | Body / response |
|---|---|---|
| `POST /api/pvault/recovery/start` | fresh `reverify` proof within 10 min (`pv_session_open` scope `enroll`) | `{"node_id","sealed_request":B64}` where `sealed_request = crypto_box_seal(JSON{pin,eph_pub,device_spki,recovery_id}, node_pub)` (hub cannot read the PIN). `202 {"recovery_id","status":"pending","ready_at":unix(now+86400)}`; hub sends `pv.recover` to the node, emails cancel link |
| `GET /api/pvault/recovery/status` | session (works while locked) | `{"recovery_id?","status":"none"\|"pending"\|"ready"\|"failed"\|"cancelled","ready_at","attempts_left?","sealed_uvk?":B64}` (`sealed_uvk` = node's `crypto_box_seal(UVK, eph_pub)`) |
| `POST /api/pvault/recovery/cancel` | session or emailed token `{"recovery_id","token?"}` | `200`; sends `pv.recover` cancel flag to the node |

The 24 h delay, PIN check and attempt cap are enforced by the node's own clock (PVAULT-NODE.md). The hub's `ready_at` is advisory.

Added during implementation (hub + browser agreement):

| Method + path | Gate | Body / response |
|---|---|---|
| `POST /api/pvault/recovery/pin` | open | `{"node_id","sealed_request":B64}` where `sealed_request = crypto_box_seal(JSON{"pin":"<10+ digits>"}, node_vault_pub)`. The body also carries `recovery_id` (fresh random id), `ts` and `sig`: the browser's signature (PVAULT-CRYPTO 5.2), which the hub forwards untouched and the node verifies. The hub forwards it as `pv.recover` `{"action":"set_pin","recovery_id","ts","sig","sealed_request"}` and waits for the node's `pv.ack`. `200 {"ok":true}`; `422 pin_weak` (node ack code `pin_weak`); `409 node_offline` / `node_unsupported`; `404 node_not_found`; 10 / hour per user |
| `POST /api/pvault/trust` | open | `{"node_id","ts","sig":B64}`: the browser's signature `pv1|trust|node_id|node_vault_fp|ts` (PVAULT-NODE 6.1). Forwarded as `pv.trust`. `200 {"ok":true}`; `409 node_offline` / `node_unsupported`; `502 node_refused`; `404 node_not_found` |

Hub behaviour decisions made while implementing (all additive to the text above):
* `GET /api/pvault/keywraps` in step-up mode: an account with no usable second factor (no verified email while the mailer is configured, no TOTP) may read the `passphrase` and `recovery` wraps (only) with any fresh logged-in session, also while the vault is locked, rate limited 20/min. Needed because the step-up proof requires the vault key, which requires the wraps. With a factor configured the route stays gated (open or enroll scope).
* A complete reverify proof clears `lock_state` for both purposes; `enroll` additionally writes the 10-minute enroll scope.
* "Usable email factor" means a verified address AND a configured mailer; with a verified address but no mailer, `stepup` is allowed (otherwise the user would have no way back in).
* Wrong-code errors: `403 invalid_code`, `410 code_expired` (no live code), `429 code_locked` (5 tries used).
* The handshake origin check treats a missing `Origin` header as a mismatch (browsers always send it on POST).
* After an item-key change (`PUT /items` with a different `wrapped_ik`), existing node grants are marked `queued` with `error:"rekey_pending"` and are not pushed until the browser re-grants (`PUT /node-grants` with the new `version`).
* `PUT /node-grants` requires the node to be in the stored roster (`error:"not_in_roster"`) and `sealed_ik` to be an 80-byte sealed box, or that box followed by the browser's 64-byte grant signature (PVAULT-CRYPTO 5.1).
* `passkey_request` and the passkey registration `options` are the inner WebAuthn `publicKey` option objects (no `{publicKey: ...}` wrapper). Assertion/attestation JSON may omit `type` and `rawId`.

## 7. Node grants, roster, inbox

| Method + path | Gate | Body / response |
|---|---|---|
| `PUT /api/pvault/node-grants` | open | `{"grants":[{"item_id","node_id","sealed_ik":B64,"version":N}]}` (`version` = item version the browser sealed for; must equal stored). Hub stores `sealed_ik` and sends `pv.put` (ct + sealed_ik) to each node (queued if offline, resent on node `hello`). `200 {"results":[{"item_id","node_id","state":"queued"\|"applied"\|"failed","error?"}]}` |
| `GET /api/pvault/node-grants` | open | `{"grants":[{"item_id","node_id","state","applied_version","error?","updated_at"}]}` (no sealed_ik) |
| `DELETE /api/pvault/node-grants/{item_id}/{node_id}` | open | `204`; sends `pv.delete`. Client should also rotate IK (re-PUT item with new IK + re-grant remaining nodes) |
| `GET /api/pvault/node-keys` | session | `{"keys":[{"node_id","vault_pub":B64,"fp","updated_at"}]}` vault public keys the nodes reported with `pv.hello` (untrusted until the user pins `fp` in the panel and signs them into the roster) |
| `PUT /api/pvault/roster` | open | `{"roster":"<canonical string>","sig":B64}`. Hub checks `sig` with `pv_state.sign_pub` over `"pv1|roster|"+bytes`, canonical form re-check (parse, re-canonicalise, equal bytes), `user_id` matches, `inbox_pub` equals `pv_state.inbox_pub`, every `nodes[].id` belongs to the user, `ts` > stored. Stores and pushes `pv.roster` to every listed node (and resends on `hello`). `200 {"ts"}` |
| `GET /api/pvault/roster` | session | `{"roster","sig","sign_pub","ts"}` or `404` |
| `GET /api/pvault/inbox` | open | `{"items":[{"id","node_id","sealed","created_at"}]}` |
| `DELETE /api/pvault/inbox/{id}` | open | `204` |

## 8. Account security (no vault gate; fresh session required where marked)

| Method + path | Body | Response / rules |
|---|---|---|
| `POST /api/account/email/set` | `{"email"}` | `users.email` already exists (NOT NULL UNIQUE, the login id, **unverified**). This sets `account_email.pending_email` (default: current login email) and sends a 6-digit OTP. `202 {"sent":true,"expires_in":600}`; `503 mailer_unavailable` |
| `POST /api/account/email/verify` | `{"code"}` | verified => `account_email.email=pending, verified_at=now`; `200 {"email","verified":true}`. Alerts and reverify codes go only to a verified address. |
| `GET /api/account/security` | n/a | `{"email":{"address","verified"},"totp":bool,"backup_codes_left":n,"passkeys":n,"mailer":bool}` |
| `POST /api/account/2fa/totp/begin` | `{}` | `200 {"secret":"<base32>","otpauth_uri":"otpauth://totp/Synus:<email>?secret=..&issuer=Synus&digits=6&period=30&algorithm=SHA1"}`; pending until confirm |
| `POST /api/account/2fa/totp/confirm` | `{"code"}` | verifies (+-1 step), activates, creates 10 backup codes: `200 {"backup_codes":["XXXXX-XXXXX",...]}` (shown once; Crockford base32 10 chars grouped 5-5) |
| `POST /api/account/2fa/totp/disable` | `{"code"\|"backup_code"}` | + requires account password in `password`; wipes totp + codes; `204` |
| `POST /api/account/2fa/backup-codes` | `{"code"}` | regenerate (TOTP code required) -> `{"backup_codes":[...]}`; `GET` returns `{"remaining":n}` only |
| `POST /api/account/passkeys/register/begin` | `{"name"}` | `200 {"options":<WebAuthn PublicKeyCredentialCreationOptions JSON>}`; extensions request `prf` (`{"prf":{}}`) so the client learns `prf.enabled` |
| `POST /api/account/passkeys/register/complete` | `{"name","credential":<AuthenticatorAttestationResponse JSON>,"prf_enabled":bool}` | `201 {"id":"<cred id B64>","name","prf":bool}` |
| `GET /api/account/passkeys` | n/a | `{"passkeys":[{"id","name","prf","created_at","last_used_at"}]}` |
| `DELETE /api/account/passkeys/{id}` | n/a | `204`; `409 passkey_in_use` if a `pv_keywraps` passkey wrap or strict mode needs it (client removes the wrap first) |

TOTP: SHA-1, 6 digits, 30 s, accept +-1 step, reject reuse of the same step (`account_totp.last_step`). OTP codes: 6 digits, stored as `HMAC-SHA256(hubKey,"otp|"+id+"|"+code)`, 10 min, 5 tries. Backup codes stored as `HMAC-SHA256(hubKey,"bk|"+user+"|"+code)`.

## 9. Rate limits (use `internal/ratelimit`, key shown)

| Route | Limit |
|---|---|
| `handshake/begin` | 30 / min per session |
| `handshake/complete` | 20 / min per session; unknown-id failures 10 / min per user |
| `reverify/send` | 5 / 10 min per user, 20 / hour per IP |
| `reverify/verify` | 10 / 10 min per user (plus per-code 5 tries) |
| `email/set`, `email/verify` | 5 / hour per user |
| `totp/*`, `backup-codes` | 10 / 10 min per user |
| `recovery/start` | 3 / day per user |
| `items` PUT/DELETE | 120 / min per user |
| `keywraps` GET | 20 / min per user |
| others | 60 / min per user |

## 10. Postgres migration 013 (`013_private_vault.sql`)

```sql
-- +goose Up
CREATE TABLE pv_state (
  user_id     text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  lock_state  text    NOT NULL DEFAULT 'ok' CHECK (lock_state IN ('ok','reverify')),
  lock_reason text    NOT NULL DEFAULT '',
  locked_at   timestamptz,
  strict      boolean NOT NULL DEFAULT false,
  sign_pub    text    NOT NULL,
  inbox_pub   text    NOT NULL,
  roster      text    NOT NULL DEFAULT '',
  roster_sig  text    NOT NULL DEFAULT '',
  roster_ts   bigint  NOT NULL DEFAULT 0,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE pv_keywraps (
  user_id     text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id          text NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('passphrase','passkey','recovery','node')),
  label       text NOT NULL DEFAULT '',
  params      text NOT NULL DEFAULT '{}',
  wrapped_uvk text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, id)
);
CREATE TABLE pv_devices (
  user_id      text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id           text NOT NULL,
  name         text NOT NULL,
  pub_spki     text NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  revoked_at   timestamptz,
  PRIMARY KEY (user_id, id)
);
CREATE TABLE pv_items (
  user_id     text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id          text NOT NULL,
  type        text NOT NULL CHECK (type IN ('env','login','note','session','connector_dek')),
  version     bigint NOT NULL,
  ct          bytea  NOT NULL DEFAULT ''::bytea,
  wrapped_ik  text   NOT NULL DEFAULT '',
  size        integer NOT NULL DEFAULT 0,
  blind_site  text   NOT NULL DEFAULT '',
  deleted_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, id)
);
CREATE INDEX pv_items_site_idx ON pv_items (user_id, blind_site) WHERE blind_site <> '';
CREATE TABLE pv_sites (
  user_id    text NOT NULL,
  blind_site text NOT NULL,
  item_id    text NOT NULL,
  PRIMARY KEY (user_id, blind_site, item_id),
  FOREIGN KEY (user_id, item_id) REFERENCES pv_items(user_id, id) ON DELETE CASCADE
);
CREATE TABLE pv_node_grants (
  user_id         text NOT NULL,
  item_id         text NOT NULL,
  node_id         text NOT NULL,
  sealed_ik       text NOT NULL,
  state           text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','applied','failed')),
  applied_version bigint NOT NULL DEFAULT 0,
  error           text NOT NULL DEFAULT '',
  updated_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, item_id, node_id),
  FOREIGN KEY (user_id, item_id) REFERENCES pv_items(user_id, id) ON DELETE CASCADE,
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);
CREATE TABLE pv_node_keys (
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id    text NOT NULL,
  vault_pub  text NOT NULL,
  fp         text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, node_id),
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);
CREATE TABLE pv_inbox (
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id         text NOT NULL,
  node_id    text NOT NULL,
  sealed     text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, id)
);
CREATE TABLE pv_session_open (
  session_id text PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  scope      text NOT NULL CHECK (scope IN ('open','enroll')),
  open_until bigint NOT NULL,
  device_id  text NOT NULL DEFAULT ''
);
CREATE TABLE pv_handshakes (
  id          text PRIMARY KEY,
  user_id     text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_id  text NOT NULL,
  device_id   text NOT NULL,
  challenge   text NOT NULL,
  origin      text NOT NULL,
  created_at  bigint NOT NULL,
  expires_at  bigint NOT NULL,
  used_at     bigint,
  sig_hash    text   NOT NULL DEFAULT ''
);
CREATE INDEX pv_handshakes_exp_idx ON pv_handshakes (expires_at);
CREATE TABLE pv_recoveries (
  user_id      text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id           text NOT NULL,
  node_id      text NOT NULL,
  status       text NOT NULL CHECK (status IN ('pending','ready','failed','cancelled')),
  sealed_request text NOT NULL,
  sealed_uvk   text NOT NULL DEFAULT '',
  attempts_left integer NOT NULL DEFAULT 5,
  ready_at     bigint NOT NULL,
  cancel_hash  text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL DEFAULT now(),
  resolved_at  timestamptz,
  PRIMARY KEY (user_id, id)
);
-- +goose Down
DROP TABLE pv_recoveries; DROP TABLE pv_handshakes; DROP TABLE pv_session_open; DROP TABLE pv_inbox; DROP TABLE pv_node_keys;
DROP TABLE pv_node_grants; DROP TABLE pv_sites; DROP TABLE pv_items; DROP TABLE pv_devices;
DROP TABLE pv_keywraps; DROP TABLE pv_state;
```

Cleanup job: delete `pv_handshakes` older than 1 h, tombstones older than 30 d, expired `pv_session_open`.

## 11. Postgres migration 014 (`014_account_security.sql`)

```sql
-- +goose Up
CREATE TABLE account_email (
  user_id       text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  email         text NOT NULL DEFAULT '',          -- verified address ('' until verified)
  verified_at   timestamptz,
  pending_email text NOT NULL DEFAULT '',
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE account_otps (
  id         text PRIMARY KEY,
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose    text NOT NULL,                        -- email_verify | reverify | enroll
  target     text NOT NULL DEFAULT '',
  code_hash  text NOT NULL,
  attempts   integer NOT NULL DEFAULT 0,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX account_otps_user_idx ON account_otps (user_id, purpose, created_at DESC);
CREATE TABLE account_totp (
  user_id      text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  secret_enc   bytea NOT NULL,                     -- hub-sealed blob (AAD "account_totp|"+user_id)
  confirmed_at timestamptz,
  last_step    bigint NOT NULL DEFAULT 0,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE account_backup_codes (
  user_id   text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  code_hash text NOT NULL,
  used_at   timestamptz,
  PRIMARY KEY (user_id, code_hash)
);
CREATE TABLE account_passkeys (
  user_id      text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id           text NOT NULL,                      -- credential id, B64
  name         text NOT NULL,
  public_key   bytea NOT NULL,
  sign_count   bigint NOT NULL DEFAULT 0,
  transports   text NOT NULL DEFAULT '[]',
  aaguid       text NOT NULL DEFAULT '',
  prf          boolean NOT NULL DEFAULT false,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  PRIMARY KEY (user_id, id)
);
CREATE TABLE account_challenges (                  -- WebAuthn ceremony state (short-lived)
  id         text PRIMARY KEY,
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       text NOT NULL,                        -- passkey_register | passkey_assert
  data       text NOT NULL,
  expires_at timestamptz NOT NULL
);
-- +goose Down
DROP TABLE account_challenges; DROP TABLE account_passkeys; DROP TABLE account_backup_codes;
DROP TABLE account_totp; DROP TABLE account_otps; DROP TABLE account_email;
```

## 12. SQLite equivalent

Pattern: `engine-go/internal/store/admin.go` (schema string constant, `CREATE TABLE IF NOT EXISTS`, applied once per `*Store` under a mutex via `sync.Map`; **never** edit `schema_control.sql`). New files `store/pvault.go` (013 tables) and `store/account_security.go` (014 tables). Type mapping: `text`->`TEXT`, `bigint/integer/timestamptz`->`INTEGER` (unix seconds), `bytea`->`BLOB`, `boolean`->`INTEGER NOT NULL DEFAULT 0`, no `CHECK ... IN` changes (keep them), no partial index `WHERE` (SQLite supports it; keep it), foreign keys to `users(id)` / `sessions(id)` / `nodes(id,user_id)` kept (control.db has them; `PRAGMA foreign_keys=ON` as the other stores do).

```sql
CREATE TABLE IF NOT EXISTS pv_state(
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  lock_state TEXT NOT NULL DEFAULT 'ok' CHECK (lock_state IN ('ok','reverify')),
  lock_reason TEXT NOT NULL DEFAULT '', locked_at INTEGER NOT NULL DEFAULT 0,
  strict INTEGER NOT NULL DEFAULT 0, sign_pub TEXT NOT NULL, inbox_pub TEXT NOT NULL,
  roster TEXT NOT NULL DEFAULT '', roster_sig TEXT NOT NULL DEFAULT '', roster_ts INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
-- pv_keywraps, pv_devices, pv_items, pv_sites, pv_node_grants, pv_node_keys, pv_inbox, pv_session_open,
-- pv_handshakes, pv_recoveries: same columns as section 10 with the type mapping above,
-- timestamps as INTEGER (created_at INTEGER NOT NULL, nullable ones INTEGER NOT NULL DEFAULT 0 meaning "unset").
-- 014: account_email, account_otps, account_totp, account_backup_codes, account_passkeys, account_challenges, same mapping.
```
Single-use handshake in SQLite: `UPDATE pv_handshakes SET used_at=?, sig_hash=? WHERE id=? AND used_at IS NULL` and check `RowsAffected==1` (use `used_at INTEGER` nullable here, not 0, so the predicate is identical in both engines).

## 13. Saved sessions, single-session sites, background refresh (migration 017)

Sites are identified by the **node origin hash** `B64(SHA-256("pv1|site|" || normOrigin))` (the id servers use, PVAULT-NODE 3.5), not the HMAC `blind_site` of items (servers cannot compute that). The hub never sees an origin, cookie or label except in `refresh` below. The browser maps hashes back to site names by hashing the origins of the user's own login and session items (`originHash`). (The older `pv_sites` table of section 10 maps item blind ids to items and is unchanged; the site policy lives in `pv_site_policy`.)

| Route | Gate | Body / answer |
|---|---|---|
| `GET /api/pvault/sessions` | initialized, not locked (vault need not be open) | `{"sessions":[{"blind_site","node_id","node_name","status":"fresh"\|"expiring"\|"expired","captured_at":unix,"refresh":{"state":"none"\|"running"\|"ok"\|"failed","at":unix,"error":""}}]}`, one row per (site, server), sorted by site then server name |
| `POST /api/pvault/sessions/refresh` | open | `{"blind_site","origin","label","node_id?"}` -> `202 {"task_id","node_id","node_name"}`. The hub verifies `SHA-256("pv1\|site\|"\|\|origin) == blind_site` and a bare `https` origin, sanitises `label` (one line, 80 chars), and runs the task on the site's owner server if it is single-session, else `node_id`, else an online server holding the session. `409 site_busy` (a fleet claim `site-label:<label>` is held; the attempt is not used up), `409 node_offline`, `409 no_session_node`, `429 refresh_rate_limited` (one attempt per site per 6 h, success or not; body `error.retry_after_s` and header `Retry-After`), `404 node_not_found`, `400 invalid_request` |
| `DELETE /api/pvault/sessions/{blind_site}` | open | `204`. Drops the health rows and refresh row of every server and sends `pv.session_forget` to every connected server. The browser also deletes the `session` items for that origin (`DELETE /api/pvault/items/{id}`, which sends `pv.delete`), so "Forget session" removes the session everywhere |
| `GET /api/pvault/sites` | initialized, not locked | `{"sites":[{"blind_site","single_session":true,"owner_node"}]}` |
| `PUT /api/pvault/sites/{blind_site}` | open | `{"single_session":bool,"owner_node":"<node id>"}` -> `200` the same. `single_session:true` needs an `owner_node` of the user (`400 owner_required`, `404 node_not_found`); `false` deletes the rule. Every change is pushed to all servers as `pv.sites` |

Automatic refresh needs no route: a server's `pv.refresh_request` goes through the same code path (rate limit, claim, owner server), and a refusal is only logged.

Tables (migration `017_pvault_sessions.sql`; SQLite creates the same three lazily in `store/pvault.go`; integers are unix seconds in both engines):

```sql
CREATE TABLE pv_session_health (user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id text NOT NULL REFERENCES nodes(id) ON DELETE CASCADE, blind_site text NOT NULL,
  status text NOT NULL CHECK (status IN ('fresh','expiring','expired')), captured_at bigint NOT NULL DEFAULT 0,
  updated_at bigint NOT NULL, PRIMARY KEY (user_id, node_id, blind_site));
CREATE TABLE pv_site_policy (user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, blind_site text NOT NULL,
  single_session integer NOT NULL DEFAULT 1, owner_node text NOT NULL DEFAULT '', updated_at bigint NOT NULL,
  PRIMARY KEY (user_id, blind_site));
CREATE TABLE pv_refresh (user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE, blind_site text NOT NULL,
  node_id text NOT NULL DEFAULT '', task_id text NOT NULL DEFAULT '',
  state text NOT NULL CHECK (state IN ('running','ok','failed')), error text NOT NULL DEFAULT '',
  started_at bigint NOT NULL, updated_at bigint NOT NULL, PRIMARY KEY (user_id, blind_site));
```

Item payload additions (browser-encrypted, plaintext only inside the vault): login `keep_alive` (bool, default true), login/session `single_session` (bool) and `owner_node` (string).

Fleet claims: a lane that works on a saved login declares `resources:["site-label:<vault login label>"]` (case and spacing are normalised; the hub cannot map labels to origin hashes, so the claim key is the label). The background refresh holds the same key while it runs, so lanes and refreshes of one site never overlap.

## 14. Hub wrap: the hub-sealed vault key (migration 044)

Added 2026-12-07 with the design decision that a logged-in user can open the vault. A new key wrap kind **`hub`** in `pv_keywraps` (CHECK widened by migration `044_pvault_hub_wrap.sql`; SQLite rebuilds the table once in `store/pvault.go`). One per user, a new one replaces the old; it does not count as a way to unlock when the last passphrase, passkey or recovery wrap is deleted, is never listed by `GET /keywraps`, and cannot be posted there.

* **Seal.** `wrapped_uvk = B64(0x01 || nonce(12) || AES-256-GCM(key, nonce, UVK, AAD = user_id))`, `key = HKDF-SHA256(ikm = master key, salt = none, info = "synus-pvault-hub-wrap-v1|" + user_id)`. `master key` is `SYNUS_MASTER_KEY` (or the key derived from `SYNUS_TOKEN_SECRET` when it is unset, as for the other hub secrets); `cmd/synus-hub` hands it to the vault routes as `Deps.PVaultMasterKey` before keyd takes the rest. Code: `internal/pvault/hubwrap.go`.
* **`PUT /api/pvault/hub-wrap`** (session, cookie, CSRF, initialised) body `{"uvk":B64 32 B}`. The browser sends the raw UVK over the authenticated session once it has opened the vault by any other means (device wrap, passphrase, recovery code, passkey) and the state shows `has_hub_wrap:false`, and at setup. The hub checks that the key derives this vault's `sign_pub` (`HKDF(UVK,"pv-sign-v1")` -> Ed25519), so a wrong or garbled key can never replace a good wrap (`400 invalid_request`). `200 {"ok":true}`.
* **`GET /api/pvault/hub-wrap`** (same gate) -> `200 {"uvk":B64}` with `Cache-Control: no-store`; `404 no_hub_wrap` (none yet, or it no longer opens, e.g. the master key changed: the browser falls back to its own unlock once and re-deposits).
* **No master key** on the hub (`Deps.PVaultMasterKey` empty): both routes answer `503 hub_wrap_unavailable` and `GET /state` has `hub_wrap_available:false`; the browser keeps the old per-browser unlock flow.
* **State** gains `has_hub_wrap:bool` and `hub_wrap_available:bool`; `keywraps` counts the wraps a person can unlock with and excludes the hub wrap.
* **Migration of existing accounts.** Nothing happens server-side. The first browser that opens the vault the old way (a trusted browser opens silently from its device wrap; any other browser asks for the passphrase, recovery code or passkey once) deposits the wrap; from then on every signed-in browser opens with no prompt.
* **Rotating `SYNUS_MASTER_KEY`** makes every stored hub wrap unreadable (`404 no_hub_wrap`). Users then open the vault once with a passphrase or recovery code and the browser re-deposits.

### 14.1 No-passphrase setup and reset (2026-12-07)

* **`POST /api/pvault/setup`** also accepts `{"sign_pub","inbox_pub","strict":false,"device":{...},"hub_uvk":B64 32 B}` with **no `keywrap`**. The hub checks that `hub_uvk` derives `sign_pub`, seals it as the vault's only wrap (kind `hub`) and returns `201 {"device_id","keywrap_id"}`. `503 hub_wrap_unavailable` without a master key; `400 invalid_request` for a key that does not match or when neither `keywrap` nor `hub_uvk` is sent. The web app uses this for every new vault; the passphrase setup is only the fallback when `state.hub_wrap_available` is false. Deleting the last device is allowed when a hub wrap exists.
* **`POST /api/pvault/reset`** (cookie + CSRF, initialised vault) body `{"confirm":true}` -> `200 {"ok":true,"items_deleted":n}`. In one transaction it deletes the caller's `pv_state` (roster included), key wraps, devices, items (cascading to sites and node grants), inbox, open rows, handshakes and recoveries, and writes `audit: pvault reset user=... items=n`. Server-reported node keys, saved-session health, site policy and everything on the servers stay. The next `GET /state` says `initialized:false`, so setup can run again. Other users are never touched.
