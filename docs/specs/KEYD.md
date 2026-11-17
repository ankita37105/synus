# synus-keyd: hub key custody sidecar (frozen v1)

Implementers: hub (`engine-go/cmd/synus-hub` subcommand + `engine-go/internal/keyd/{server,client}`), connectors/hubkeys callers (use `keyd.Client`, no more direct `master` use), store (`user_deks`, `connector_use_log`). Pairs with `PVAULT-CRYPTO.md` (zero-knowledge connector mode `connector_dek`/leases) and `PVAULT-NODE.md`.

## 0. Goal and honest limits
A DB dump, or a bug in the hub's web-facing process, must not yield the master key or OAuth refresh tokens. The web process only ever receives short-lived access tokens, per call, purpose-bound. Isolation level is reported to the admin panel: `uid_split` (full), `same_uid` (protects DB dumps only; the hub process can read keyd's files and `/proc/self/environ` of its own spawn), `in_process` (keyd failed to start, legacy behaviour, loud warning).

## 1. Process model

* Binary: the same `synus-hub`; `synus-hub keyd` is the sidecar subcommand. The hub's `main` starts it as a child before serving (`os/exec`, `Setpgid`, stdout/stderr to hub log with prefix `keyd:`), waits up to 5 s for the socket to accept a `ping`, restarts it with backoff (1 s, 2 s, ... 30 s) if it dies; the hub's keyd client retries 3x per call with 200 ms backoff and returns `503 keyd_unavailable` to users otherwise.
* Fallback (never break an existing deploy): if spawn or handshake fails twice, hub falls back to `in_process` mode (the old direct `master` path, v1 blobs only; no v2 writes) and sets admin warning `keyd_degraded`.
* **UID drop.** The current Dockerfile (repo root `Dockerfile`, runtime stage) ends with `USER synus` (uid **10001**), so the hub is NOT root and uid drop is **not possible today**: keyd would run as 10001 too (`same_uid`). To get `uid_split` the runtime stage must change: add `useradd --uid 10002 synus-keyd`, drop `USER synus`, `chown synus-keyd /data/keyd` at start, and have the process start as root: `synus-hub` (root) creates `/data/keyd` 0700 owned 10002, spawns keyd with `SysProcAttr.Credential{Uid:10002,Gid:10002}`, then drops itself to 10001 with `syscall.Setgroups(nil)`, `Setgid(10001)`, `Setuid(10001)` (process-wide since Go 1.16) before opening any listener or DB. Needs CAP_SETUID/CAP_SETGID (present by default for root in Docker/Coolify). The `/data` volume keeps owner 10001 from earlier deploys; only `/data/keyd` is created/chowned by the root phase. If the container is started non-root the code skips all of this and reports `same_uid`. Builders must keep `USER` unchanged unless the Dockerfile owner (U11) explicitly does the above change.
* keyd hardening (both modes): `prctl(PR_SET_DUMPABLE,0)`, `RLIMIT_CORE=0`, `mlock` best effort on key pages, clears `SYNUS_MASTER_KEY`/`SYNUS_TOKEN_SECRET` from its env after reading, never logs key material, no network access except outbound HTTPS to OAuth token endpoints.
* Socket: `/run/synus/keyd.sock` when `/run/synus` exists and is writable (mode 0660, group = hub's gid under `uid_split`), else `$SYNUS_DATA_DIR/keyd/keyd.sock` (default `/data/keyd/keyd.sock`; directory 0700 owned by the keyd uid, socket 0600; under `uid_split` the directory is 0710 and the socket 0660, group = hub gid). `SO_PEERCRED` check on every connection: uid must equal the hub's uid (`uid_split`) or keyd's own uid (`same_uid`). Reuse the peercred helper pattern from `link/internal/delegate/peercred_linux.go` (copy into `internal/keyd`).

## 2. Master key

| Material | Source | Use |
|---|---|---|
| `M2` (current master) | `SYNUS_MASTER_KEY` if set (same decode as `resolveMasterKey`: std/raw base64 or verbatim, >=32 bytes), else `/data/keyd/master.key` (32 random bytes, generated on first start with `O_EXCL`, mode 0600, owner keyd) | wraps per-user DEKs (v2) |
| `M1` (legacy master) | exactly what the hub used before: `SYNUS_MASTER_KEY`, or if unset `HMAC-SHA256(SYNUS_TOKEN_SECRET,"synus-hub/master-key/v1")` | only to OPEN v1 blobs; keyd reads `SYNUS_TOKEN_SECRET` for this once at start (hub passes it in the child env) |

**Key-custody hardening.** (a) *Shared mode*: with Valkey / several replicas (`SYNUS_KEYD_SHARED=1`) and no `SYNUS_MASTER_KEY`, keyd refuses to start; it never derives the KEK from `SYNUS_TOKEN_SECRET` (the hub holds that secret). Non-shared deployments are unchanged. (b) *Directory trust*: the hub uid owns `/data`, so it could swap `/data/keyd` for its own directory or a symlink. The root phase (`prepareSplit`) `Lstat`s the path, refuses symlinks and non-directories, opens it `O_DIRECTORY|O_NOFOLLOW`, and checks the owner on the open fd: root-owned (first creation: created root `0700`, then chowned to keyd) or keyd-owned is accepted (chown/chmod `0710` go through the fd, children via `Lchown`); owned by anyone else (the hub uid) is refused with a clear error and the hub falls back to `same_uid`. An operator migrating a `same_uid` deployment whose directory is hub-owned sets `SYNUS_KEYD_ADOPT_HUB_OWNED=1` once to hand it to keyd. (c) *Key file*: keyd opens `master.key` with `O_NOFOLLOW` and requires a regular file owned by its own euid, mode `0600`, a single hard link; otherwise it fails (`KeyFileError`) instead of falling back.

No new required env var. When `SYNUS_MASTER_KEY` is set, `M1 == M2`. After the lazy migration finishes (admin panel shows "v1 blobs remaining: 0") `M1` is no longer needed. Hub process stops reading `SYNUS_MASTER_KEY` for blob crypto and `os.Unsetenv`s it after spawning keyd.

KEK: `KEK = HKDF-SHA256(M2, salt=empty, info="synus-keyd/kek/v2", L=32)`.

## 3. Per-user data keys and blob v2

Migration 015 table `user_deks`: `dek_wrapped` = `0x01 | nonce(24) | XChaCha20-Poly1305(KEK, DEK, AAD="keyd|dek|"+user_id+"|"+ver)`. One active DEK per user (`ver` increments on `dek.rotate`; old versions kept until all blobs re-encrypted).

**Blob v2** (all hub-held ciphertexts: `connectors.blob`, `secret_blobs.blob`, `connector_clients.blob`, `connector_pending.blob`, TOTP secrets):

```
0x02 | dek_ver (u32 BE) | nonce (24) | XChaCha20-Poly1305(DEK_u[dek_ver], plaintext, AAD)  (ciphertext||tag)
AAD = "keyd|v2|" + purpose + "|" + user_id + "|" + object_id
```
`golang.org/x/crypto/chacha20poly1305.NewX` (already in go.mod). v1 layout is unchanged (`0x01 | wrapNonce12 | wrappedDEK48 | nonce12 | ct`, AES-256-GCM, AAD `user_id|id`, KEK infos `synus-connectors-v1` for purpose `connector`, `synus-hub/hub-secrets/kek/v1` for purposes `hubkey`/`model_key`). Dispatch on the first byte.

**Lazy migration:** every `unwrap` of a v1 blob returns the plaintext AND `{"upgrade":{"blob":<v2 bytes>}}`; the caller stores it with a compare-and-swap on `updated_at`. A background pass (rate 20/s) upgrades the rest. Never delete v1 reading support in this release.

## 4. Protocol

Framing: `uint32` big-endian length + UTF-8 JSON, max frame 1 MiB. Request `{"v":1,"id":"<c>","op":"...","user_id":"...","args":{...}}`; response `{"v":1,"id":"<c>","ok":true,"result":{}}` / `{"ok":false,"error":{"code","message"}}`. One request in flight per connection; hub keeps a pool of 8.

Error codes: `bad_request`, `purpose_denied`, `not_found`, `auth_failed` (blob won't open: wrong user/AAD/tamper), `rate_limited`, `lease_missing`, `provider_error`, `unavailable`, `internal`.

| op | args | result |
|---|---|---|
| `ping` | `{}` | `{"isolation":"uid_split\|same_uid","m1":bool,"version"}` |
| `wrap` | `{"purpose","object_id","plaintext":B64}` | `{"blob":B64}` (v2) |
| `unwrap` | `{"purpose","object_id","blob":B64}` | `{"plaintext":B64,"upgrade?":{"blob":B64}}` |
| `token` | `{"connector_id","node_id","tool","purpose","task_id?","scopes?":[..]}` | `{"access_token","expires_at","token_type":"Bearer"}` (<= 1 h, never a refresh token) |
| `lease.put` | `{"connector_id","dek":B64,"ttl_s":900,"source":"browser\|node:<id>"}` | `{"expires_at"}` (RAM only, zero-knowledge connectors, max 15 min) |
| `lease.get` | `{"connector_id"}` | `{"dek":B64,"expires_at"}` (only callable for purpose `connector_zk`; via the same peer as the hub) |
| `lease.drop` | `{"connector_id"}` | `{}` |
| `dek.rotate` | `{}` | `{"dek_ver"}` (new DEK; re-encryption pass scheduled) |
| `stats` | `{}` | `{"isolation","v1_remaining":n,"deks":n,"uptime_s"}` (admin panel) |

`user_id` is mandatory on every op except `ping`/`stats`; keyd derives the AAD from it, so a blob moved to another user fails with `auth_failed`.

### 4.1 Purpose allowlist (hard-coded in keyd)

| purpose | `wrap`/`unwrap` allowed | object_id | Notes |
|---|---|---|---|
| `connector` | yes | connector id | refresh/access token bundle blob; `unwrap` of it is allowed ONLY to keyd's own `token` flow, NOT to the hub: hub gets `purpose_denied` for `unwrap` on `connector` (hub only calls `token`). `wrap` allowed (hub stores a freshly received OAuth token bundle once, at connect time) |
| `connector_client` | yes | server host | RFC 7591 client secrets |
| `connector_pending` | yes | state hash | in-flight OAuth state |
| `hubkey` | yes | secret id | cloud-mode model keys (existing `secret_blobs`); hub may `unwrap` (it must call the provider); rate-limited |
| `account_totp` | yes | user id | TOTP seed |
| `connector_zk` | lease ops only | connector id | no blob |

Anything else is `purpose_denied`. `token` additionally requires: connector row exists for `user_id`, `connector_id` owned by user, `node_id` is `""` (cloud/hub) or one of the user's nodes, `tool` non-empty (<=128), `purpose` in `{"mcp_call","oauth_refresh","connector_test"}`.

### 4.2 Token minting
keyd decrypts the connector bundle, refreshes with the provider when the access token has < 120 s left (single-flight per connector; keyd writes the new bundle back itself through its own narrow DB handle, which may only update `connectors.blob`/`status` and insert into `connector_use_log` and `user_deks`), returns `{access_token, expires_at}`. If the provider rotated the refresh token, keyd stores the new bundle (CAS). On provider failure `provider_error` + connector status `expired` via the same narrow handle.

### 4.3 Rate limits (per user, keyd-side, in memory)
`token`: 120 / min per (user, connector), 600 / min per user; `unwrap hubkey`: 60 / min per user; `wrap`: 120 / min; `lease.put`: 10 / min per connector; per user 20 ops / s, then a global ceiling of 200 ops / s (the per-user bucket is checked first so one flooding user cannot consume the global budget). Exceeded: `rate_limited` with `retry_after_ms`.

### 4.4 Audit
Every `token` (success or fail), `lease.*`, `unwrap hubkey` and `dek.rotate` writes one row to `connector_use_log` (never blocks the reply for > 50 ms; buffered channel 1024, drop counter exposed in `stats`). The UI shows "Gmail used by server vps-3 for send_email at 14:02".

### 4.5 Leases across hub replicas (migration 020)
Each replica has its own keyd engine, so a lease granted on replica A must be visible on B. The shared piece is a **lease registry** (`keyd.LeaseRegistry`, implemented by the Postgres store on table `keyd_leases` from `020_keyd_leases.sql`, and by the SQLite store on a lazily created table of the same name): one row per `(user_id, connector_id)` with `expires_at`, `source`, `updated_at`. **It never holds key material**: the lease DEK stays in the RAM of the replica that received `lease.put`.

Effects:
- `lease.status` is answered from the registry, so every replica agrees on locked/unlocked and on the expiry.
- `lease.drop` / `zk.disable` delete the row; every replica rechecks the row before using a cached key and forgets it at once if the row is gone or expired (fail closed: if the registry cannot be read, the key is not used).
- A replica that sees an active row but holds no key (lease taken on another replica) answers `lease.get` / sealing with `lease_missing` ("active on another replica; unlock again"); the next browser or node `lease.put` (renewals run every few minutes) lands on whichever replica serves it and fills that replica's RAM. This is the deliberate trade-off of the zero-knowledge model: sharing the key through the DB or Valkey would be key storage, which `lease.put` is specified not to do.
- `stats.leases` counts registry rows that have not expired.

A DB without the registry (tests with a bare `keyd.DB`) keeps leases purely in memory. Valkey is not used for leases.

## 5. Migration 015 (`015_keyd.sql`)

```sql
-- +goose Up
CREATE TABLE user_deks (
  user_id     text    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  ver         integer NOT NULL,
  dek_wrapped bytea   NOT NULL,
  active      boolean NOT NULL DEFAULT true,
  created_at  timestamptz NOT NULL DEFAULT now(),
  retired_at  timestamptz,
  PRIMARY KEY (user_id, ver)
);
CREATE UNIQUE INDEX user_deks_active_idx ON user_deks (user_id) WHERE active;

CREATE TABLE connector_use_log (
  id           bigserial PRIMARY KEY,
  user_id      text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  connector_id text   NOT NULL,
  node_id      text   NOT NULL DEFAULT '',        -- '' = hub / cloud chat
  tool         text   NOT NULL DEFAULT '',
  purpose      text   NOT NULL,                   -- mcp_call | oauth_refresh | connector_test | lease_put | lease_get | hubkey_unwrap | dek_rotate
  task_id      text   NOT NULL DEFAULT '',
  ok           boolean NOT NULL,
  code         text   NOT NULL DEFAULT '',        -- error code when not ok
  at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX connector_use_log_user_idx ON connector_use_log (user_id, at DESC);
CREATE INDEX connector_use_log_conn_idx ON connector_use_log (user_id, connector_id, at DESC);
-- +goose Down
DROP TABLE connector_use_log; DROP TABLE user_deks;
```

Retention: delete rows older than 90 days daily. `connector_audit` (migration 009, approvals/tool calls by task) stays; `connector_use_log` is the credential-use record.

SQLite (lazy, file `store/keyd.go`, pattern `store/admin.go`):

```sql
CREATE TABLE IF NOT EXISTS user_deks(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, ver INTEGER NOT NULL,
  dek_wrapped BLOB NOT NULL, active INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL, retired_at INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id, ver));
CREATE UNIQUE INDEX IF NOT EXISTS user_deks_active_idx ON user_deks(user_id) WHERE active=1;
CREATE TABLE IF NOT EXISTS connector_use_log(
  id INTEGER PRIMARY KEY AUTOINCREMENT, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  connector_id TEXT NOT NULL, node_id TEXT NOT NULL DEFAULT '', tool TEXT NOT NULL DEFAULT '',
  purpose TEXT NOT NULL, task_id TEXT NOT NULL DEFAULT '', ok INTEGER NOT NULL, code TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS connector_use_log_user_idx ON connector_use_log(user_id, at DESC);
CREATE INDEX IF NOT EXISTS connector_use_log_conn_idx ON connector_use_log(user_id, connector_id, at DESC);
```

With SQLite the hub and keyd both open the DB file (WAL, `busy_timeout`); keyd only touches the three tables named in 4.2.

## 6. Admin and UI
`GET /api/admin/keyd` (admin) returns `stats` plus `{"isolation_note":"..."}`; panel warns on `same_uid` / `in_process` ("isolation degraded: run the container as root with the keyd uid split, see docs"). `GET /api/connectors/{id}/usage?limit=50` returns `connector_use_log` rows (`{at,node_id,node_name?,tool,purpose,ok}`) for the Connectors "used by" list.

## 7. Zero-knowledge connector mode (summary of how it composes)
Connector blob is encrypted by the user's `connector_dek` (PVAULT item, also granted to the user's nodes). Hub holds no usable key; `lease.put` supplies the DEK from an unlocked browser or from an online node (`source` recorded); keyd keeps it in RAM <= 15 min, `token` uses it, expiry or `lease.drop` forgets it. No lease -> `lease_missing` and the scheduled job reports "connector locked".

## 8. Tests to write
Wrong user / wrong object id / flipped byte -> `auth_failed`; `unwrap connector` from hub -> `purpose_denied`; v1 open + upgrade CAS; rotate keeps old blobs readable; token refresh single-flight; rate limits with a fake clock; audit row per call; peercred rejection; master from env vs file vs token-secret-derived (M1); restart keeps `master.key`; in-process fallback flag; secrets absent from logs (grep test).
