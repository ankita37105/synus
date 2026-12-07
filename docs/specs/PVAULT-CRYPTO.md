# Private Vault: crypto spec (frozen v1)

Implementers: browser (`web-panel/src/lib/vault/*`, libsodium-wrappers), hub (Go, verifies signatures only), node (`link/cmd/synus-vaultd`, Go, `golang.org/x/crypto`), Python (never touches these keys). Any deviation breaks interop: change this file first.

## 0. Global rules

| Rule | Value |
|---|---|
| Base64 | libsodium `URLSAFE_NO_PADDING` everywhere (RFC 4648 section 5, no `=`). Go: `base64.RawURLEncoding`. Decoders MUST reject `+`, `/`, `=`. |
| Exception 1 | `node_pub` in this spec is the **vault public key** of `synus-vaultd` (its own X25519 key, reported by the node in `pv.hello`), NOT `nodes.pubkey` (that is synus-link's key and is std base64). Fingerprint `fp` = `wire.PubKeyFingerprint`-style over the raw 32 bytes (SHA-256, first 20 bytes, base32, groups of 4), computed on the vault key; the user pins it in the panel. |
| Exception 2 | Device wrap uses WebCrypto AES-GCM (no XChaCha in WebCrypto); its bytes are stored locally only (section 3.4). |
| AEAD | `crypto_aead_xchacha20poly1305_ietf` (key 32, nonce 24, tag 16). Nonce is random (`randombytes_buf(24)`), never reused, never derived. |
| Strings | UTF-8, passphrases NFKC-normalised first. AAD strings are ASCII, fields joined by `\|`, integers in decimal without padding. |
| Hash/KDF | HKDF = RFC 5869 HKDF-SHA256, salt = empty (zero-filled), `L` = 32. Browser: WebCrypto `HKDF` or `crypto_kdf_hkdf_sha256_*`; Go: `crypto/hkdf` or `x/crypto/hkdf`. Output must be byte-identical. |
| Randomness | `crypto.getRandomValues` / libsodium only. |
| Zeroing | UVK, IKs, derived keys held in `Uint8Array`, `sodium.memzero` on lock. Never put them in localStorage, URL, logs or the hub. |
| Origin normalisation | `normOrigin(url)`: parse with WHATWG URL; `scheme://host[:port]`; lowercase; IDNA/punycode host; drop default ports (80/443); no path, query, fragment, trailing slash. Scheme must be `https`, except `http://localhost`, `http://127.0.0.1`, `http://[::1]`. Invalid input returns error, never a best effort. |

## 1. Blob format (`pv1 blob`)

All AEAD outputs use one layout, then URL-safe base64 for storage/JSON:

```
blob = 0x01 (version, 1 byte) || nonce (24 bytes) || ciphertext||tag
```

`seal(key, plaintext, aad) -> blob`; `open(key, blob, aad) -> plaintext | error`. Unknown version byte is a hard error (no fallback). Minimum blob length 1+24+16 = 41 bytes.

### AAD table (exact strings; `U`=user_id, `I`=item_id, `T`=item type, `N`=version)

| Purpose | Key | AAD |
|---|---|---|
| item payload | IK | `pv1\|item\|U\|I\|T\|N` |
| wrapped item key | UVK | `pv1\|ik\|U\|I\|T` |
| wrapped UVK (passphrase/passkey/recovery) | wrapKey | `pv1\|uvk\|U\|KIND\|WRAP_ID` (`KIND` in `passphrase`,`passkey`,`recovery`) |
| device wrap (WebCrypto AES-GCM) | device key | `pv1\|dev\|U\|DEVICE_ID` |
| node-sealed record at rest (vaultd, see PVAULT-NODE.md) | node data key | `pv1\|node\|U\|I\|N` |

`U` is the hub user id (string as in `users.id`). Ids (`I`, `WRAP_ID`, `DEVICE_ID`) are client-generated: `B64(randombytes(16))`, charset `[A-Za-z0-9_-]`, 22 chars; hub rejects any other shape.

## 2. Key hierarchy

> **Amendment 2026-12-07.** UVK is still generated in the browser and every item is still encrypted in the browser, but the hub now also keeps UVK sealed under a key derived from its master key (the `hub` wrap, PVAULT-API section 14). That ends zero knowledge towards whoever holds both the database and `SYNUS_MASTER_KEY`. The other wraps below are unchanged and remain the way to open the vault without the hub.

```
UVK (32 random bytes, browser only)
 |- wrapped by: passphrase | passkey PRF | recovery code | device key | node seal (recovery only) | hub wrap (server-side AES-GCM under the master key)
 |- IK_i (32 random bytes per item) --XChaCha(UVK, AAD ik)--> wrapped_ik (stored at hub)
 |      '-- payload JSON --XChaCha(IK_i, AAD item)--> ct (stored at hub)
 |      '-- crypto_box_seal(IK_i, node_pub) --> sealed_ik (per granted node)
 |- HKDF(UVK,"pv-sign-v1")   -> Ed25519 seed -> signing key pair   (roster, step-up proofs)
 |- HKDF(UVK,"pv-inbox-v1")  -> seed -> crypto_box_seed_keypair()  (inbox X25519)
 '- HKDF(UVK,"pv-blind-v1")  -> BK (32 B) -> blind_site = B64(HMAC-SHA256(BK, normOrigin))
```

* UVK: `randombytes_buf(32)` at setup. Never leaves the browser except inside a wrap (3.x).
* IK: fresh per item at creation. Reused across versions of that item. Rotated (new IK, re-encrypt, re-grant) when a node grant is revoked.
* Padding: payload plaintext is `sodium.pad(json_utf8, 256)` (ISO/IEC 7816-4, block 256) before sealing; `sodium.unpad` after opening.
* Signing: `crypto_sign_seed_keypair(seed)` where `seed = HKDF(UVK, info="pv-sign-v1")`. Public key `sign_pub` (32 B) is sent to the hub at setup.
* Inbox: `crypto_box_seed_keypair(HKDF(UVK, info="pv-inbox-v1"))`. `inbox_pub` (32 B) is sent to the hub at setup and relayed to nodes (`pv.inbox_pub`).
* Blind: `blind_site` lets nodes/hub find "a login exists for this site" without learning the site.

## 3. UVK wraps

A wrap record (hub table `pv_keywraps`, except device wraps) is `{id, kind, params, wrapped_uvk}`; `wrapped_uvk = B64(seal(wrapKey, UVK, AAD "pv1|uvk|U|KIND|WRAP_ID"))`.

### 3.1 Passphrase
`wrapKey = crypto_pwhash(32, NFKC(passphrase), salt16, opslimit, memlimit, crypto_pwhash_ALG_ARGON2ID13)`.

```json
{"kind":"passphrase","params":{"alg":"argon2id13","opslimit":3,"memlimit":268435456,"salt":"<B64 16 bytes>"}}
```

| Profile | memlimit | opslimit |
|---|---|---|
| desktop (default) | 268435456 (256 MiB) | 3 |
| mobile (coarse pointer or `deviceMemory`<=4) | 67108864 (64 MiB) | 3 |
| **floor (reject below)** | 67108864 | 2 |

Floor is enforced on create AND on every unwrap of a record loaded from the hub (a malicious hub could serve weakened params): refuse, show "vault parameters are too weak, contact support". Also reject `alg != "argon2id13"` and `salt` != 16 bytes. Passphrase minimum 12 characters (client-side).

### 3.2 Passkey (WebAuthn PRF)
Registration requests `extensions.prf.eval.first = prfSalt` where `prfSalt` = 32 random bytes generated once per credential and stored in the wrap params. WebAuthn hashes it as `SHA-256("WebAuthn PRF\0" || prfSalt)` itself; do not pre-hash. On get(), eval the same `prfSalt`.

`wrapKey = HKDF-SHA256(ikm = prfOutput (32 B), salt = empty, info = UTF8("pv-passkey-v1|" + credId_b64url), L = 32)`; `credId_b64url` is the credential id, URL-safe no padding.

```json
{"kind":"passkey","params":{"cred_id":"<B64>","prf_salt":"<B64 32 bytes>"}}
```
Passkeys without PRF support are 2FA-only (account_passkeys), they never get a wrap.

### 3.3 Recovery code
`raw = randombytes_buf(20)` (160 bit). Display: Crockford base32 (alphabet `0123456789ABCDEFGHJKMNPQRSTVWXYZ`, no padding, 32 chars) in 8 groups of 4 joined by `-`. Input normalisation: strip spaces/dashes, uppercase, map `I`,`L` to `1`, `O` to `0`, reject others; decode to 20 bytes.

`wrapKey = HKDF-SHA256(ikm = raw, salt = empty, info = "pv-recovery-v1", L = 32)` (no stretching needed at 160 bit). `params` = `{}`. Shown once at creation; only the wrap is stored. At most 1 active recovery wrap (creating a new one deletes the old one).

### 3.4 Device wrap (local only)
IndexedDB database `pv-device`, object store `keys`:

| key | value |
|---|---|
| `aes` | `CryptoKey` AES-GCM-256, `extractable:false`, usages `encrypt,decrypt` |
| `ecdsa` | `CryptoKeyPair` ECDSA P-256, private `extractable:false` (usage `sign`); public SPKI registered at hub (`/devices`) |
| `meta` | `{device_id, user_id, created_at}` |
| `wrapped_uvk` | `Uint8Array`: `iv(12) \|\| ciphertext\|\|tag(16)` from `AES-GCM(aes, iv=random12, additionalData=UTF8("pv1|dev|U|DEVICE_ID"), UVK)` |

The hub never stores a device wrap and does not need one. Revoking a device at the hub only blocks handshakes (the local wrap becomes useless without a handshake-opened session, but a stolen browser profile can still unwrap offline: mitigated by idle auto-lock, strict mode, and "forget this device" which deletes the IndexedDB entries). Store keys keyed per user id: `aes:U`, `ecdsa:U`, `meta:U`, `wrapped_uvk:U`.

### 3.5 Node seal (recovery only)
`wrapped_uvk = B64(crypto_box_seal(UVK, node_pub))`, record `{"kind":"node","params":{"node_id":"...","fp":"AAAA-..."}}` (max 2 per user, only pinned/rostered nodes). No AAD (sealed box); the node binds the request context itself (PVAULT-NODE.md recovery). Only the recovery flow uses it; normal unlock never does.

## 4. Item payloads

Plaintext is UTF-8 JSON object with `"v":1` and the fields below, padded per section 2. Unknown extra fields are preserved by the browser and ignored by nodes. `label` (1-64 chars, `[A-Za-z0-9._ -]`, unique per user case-insensitively, enforced by the browser) is how agents refer to items; `note` uses `title` as its label. Hub never sees plaintext, so it cannot validate; size caps are on `ct` (64 KiB, `session` 1 MiB).

| type | JSON |
|---|---|
| `env` | `{"v":1,"label":"OpenAI","name":"OPENAI_API_KEY","value":"sk-...","allowed_hosts":["api.openai.com"],"notes":""}` `name` matches `^[A-Za-z_][A-Za-z0-9_]{0,63}$` (env var name for `exec_env`); `allowed_hosts` optional (empty = `http` op refused) |
| `login` | `{"v":1,"label":"Shop","url":"https://shop.example/login","origins":["https://shop.example"],"username":"bob","password":"...","totp_secret":"JBSWY3DPEHPK3PXP","allowed_hosts":["shop.example","*.shop.example"],"notes":""}` `origins[]` normalised (section 0); `totp_secret` optional RFC 4648 base32 or `otpauth://` URI; `allowed_hosts` are lowercase hostnames, `*.` prefix = any subdomain, no ports, no IPs unless exact. Empty `allowed_hosts` = `http` op refused. |
| `note` | `{"v":1,"title":"...","body":"..."}` |
| `session` | `{"v":1,"label":"Shop session","origin":"https://shop.example","storage_state":{"cookies":[...],"origins":[...]},"captured_at":1760000000,"node_id":"n_abc"}` `storage_state` is exactly Playwright's `storageState()` JSON |
| `connector_dek` | `{"v":1,"label":"Gmail","connector_id":"c_abc","dek":"<B64 32 bytes>"}` zero-knowledge connector mode (KEYD.md) |

Hub-visible item columns (everything else is inside `ct`): `id, type, version, size, blind_site, created_at, updated_at`. `blind_site` is set for `login` and `session` items (per origin; if `origins[]` has several, the first; additional ones are written to `pv_sites`).

### 4.1 connector_dek (Private connectors)
A Private connector (KEYD 7) is sealed under a random 32-byte DEK. When the user has an open Private Vault the DEK is a vault item instead of a key the user pastes:

- Payload `{"v":1,"label":"connector Gmail","connector_id":"c_abc","dek":B64}`. `dek` is URL-safe unpadded base64 of exactly 32 bytes (section 0; nodes reject `+`, `/`, `=`). `connector_id` is the hub connector id; the browser finds the item by it. `label` is generated (`connector <name>`, made unique); it is a normal item label.
- Enable: the browser makes the DEK, saves the item FIRST (so the key cannot be lost), then calls `POST /api/connectors/{id}/private` with the DEK in standard padded base64 (the hub endpoint format). If that call fails the browser deletes the new item. Re-enabling reuses an existing item for the connector.
- Unlock: the browser reads the DEK from the item and calls `POST /api/connectors/{id}/unlock` (15 minute lease, KEYD `lease.put`, source `browser`). No typing.
- Servers: the item follows the normal `scope` rule (default `all`). It is granted (`sealed_ik`) to every pinned, rostered server like any other item, so an online server can supply a lease (`source` `node:<id>`) for scheduled jobs while the browser is closed. Removing a server from scope rotates the item key (section 5), but the DEK itself does not change; to cut off a server for good, disable Private mode and enable it again (new DEK).
- Disable: `DELETE /api/connectors/{id}/private`, then the browser deletes the item.
- Fallback: with no vault set up, or while it is locked, the pasted-key flow is unchanged (the user stores the key; nothing is in the vault). A connector made private that way has no item, and unlock asks for the key.
- The hub never sees the item plaintext; nodes validate `dek` (32 bytes) when they store it. Open item for the node and cloud-agent label lists: `connector_dek` items should be left out of what agents may use (not verified here).

## 5. Item key delivery to nodes
`sealed_ik = B64(crypto_box_seal(IK, node_pub))` where `node_pub` is the node's X25519 key from the **verified roster** (never straight from the hub). The browser sends `{item_id, node_id, sealed_ik}` (PVAULT-API `/node-grants`). The hub relays `{item_id, version, type, ct, sealed_ik}` to the node, which opens `sealed_ik` with its X25519 private key and opens `ct` with the AAD in section 1 (this binds user, item id, type and version, so the hub cannot swap or replay stale versions: node refuses `version` lower than the stored one).

### 5.1 Signed grants (a compromised hub must not be able to plant items)
`sealed_ik` is an anonymous sealed box: anyone who knows the node's public key, the hub included, can seal a key of its choosing and pair it with a `ct` it encrypted itself. So the browser also signs every grant with the vault signing key (the `sign_pub` pinned in the roster):

`grant_sig = crypto_sign_detached(UTF8("pv1|grant|"+user_id+"|"+item_id+"|"+type+"|"+version+"|"+node_id+"|"+hex(sha256(ct))+"|"+hex(sha256(sealed_box))), signSecretKey)`

`ct` and `sealed_box` are the decoded bytes; `version` is decimal; `node_id` is the receiving node's id in the roster; hex is lowercase. The value stored and relayed as `sealed_ik` is `B64(sealed_box(80 B) || grant_sig(64 B))` (144 bytes), so the hub's grant store and the `pv.put` frame need no schema change (the hub accepts 80 or 144 bytes). Because the signature covers `ct` and `version`, every edit needs a fresh grant: after saving a new version the browser re-PUTs `/node-grants` for each granted node (a node that applied an older version, or a failed grant, is re-signed at the next share sync). The node verifies against its pinned `sign_pub` in `pv.put` (PVAULT-NODE 1, `pv.put`).

### 5.2 Recovery frames
`pv.recover` `set_pin` is signed the same way: `sig = crypto_sign_detached(UTF8("pv1|recover|set_pin|"+recovery_id+"|"+hex(sha256(sealed_request))+"|"+ts), signSecretKey)`, with `recovery_id` a fresh random id (nonce) and `ts` unix seconds. The node accepts it only inside +/-10 minutes and only once per `(action, recovery_id)`. `start` is NOT signed: recovery runs on a device that lost the UVK, so it is authenticated by the PIN sealed inside its request (a PIN only a signed `set_pin` can install), the 24 h delay and the cancel mail. A signed `set_pin` over an existing PIN is a rotation and needs nothing else (the signature already proves an unlocked vault).

## 6. Roster (browser-signed list of the user's servers)
Canonical JSON: UTF-8, object keys sorted bytewise lexicographically at every level, no whitespace, integers only, strings escaped per RFC 8259 minimal escapes; `nodes` sorted by `id`.

```json
{"inbox_pub":"<B64 32 B>","nodes":[{"fp":"ABCD-EFGH-...","id":"n_1","pub_b64":"<URL-safe B64 of the raw 32-byte vault X25519 key>"}],"ts":1760000000,"user_id":"u_1","v":1}
```

`sig = B64(crypto_sign_detached(UTF8("pv1|roster|") || canonicalBytes, signSecretKey))`. Frame/API carries `{roster: "<canonical string>", sig, sign_pub}`; consumers verify the exact canonical string bytes (do not re-serialise). `ts` must be strictly greater than the last accepted roster `ts` (anti-rollback). `inbox_pub` is inside the roster so nodes learn it authenticated (a hub could otherwise swap it and read `save_login` passwords). The browser builds a roster only from nodes whose vault fingerprint the user pinned. The node pins `sign_pub` on first roster but treats it as **unconfirmed** until confirmed (install-time `--vault-fp`, the panel button, or `synus-vaultd trust-confirm <fingerprint>` run locally as root), where the fingerprint is the one the browser shows for the signing key (Settings > Private Vault > Servers; same format as server fingerprints, computed from `sign_pub`). An unconfirmed node refuses grants, session sync and recovery (`trust_unconfirmed`); roster updates signed by the same key are still accepted. The strongest way to confirm is the install command's `--vault-fp` (written to `vaultd.json`; PVAULT-NODE 6.1), so no shell is needed; the panel's "Trust this server's vault" button (browser-signed `pv1|trust|node_id|fp|ts`) is explicit TOFU and does not stop a hub that swapped `sign_pub`. This closes trust-on-first-use against a hub that substitutes its own `sign_pub` when `--vault-fp` was used. A different `sign_pub` is rejected until `synus-vaultd trust-reset` is run locally as root. Installs that already pinned a roster before this rule stay trusted.

## 7. Inbox (node to user, asynchronous)
Node seals `{"type":"<t>","payload":{...},"node_id":"...","ts":unix}` as UTF-8 JSON with `crypto_box_seal` to `inbox_pub`: `sealed = B64(crypto_box_seal(json, inbox_pub))`. Inbox messages never overwrite saved data: a `save_login` (different password) or `session` for an existing login/session becomes a *pending review* item (payload `scope: []`, so it is not shared with any server, and `pending_review: {replaces, node_id?, ts}`). The vault UI shows what would change and the user accepts or discards it; accepting keeps the old password in `previous_passwords` (newest first, max 3). A second proposal replaces the pending item instead of piling up. Types: `save_login` `{origin,username,password,label?}`, `session` `{origin,storage_state,captured_at}`, `env` `{name,value}`. At next unlock the browser opens it with the inbox keypair, creates a real item, then `DELETE /api/pvault/inbox/{id}`. Hub stores `{id,node_id,sealed,created_at}` only (max 256 KiB per row, 500 rows per user).

### 7.1 Node-to-node session sync
A sibling server receives a captured session as `pv.session_sync` (PVAULT-NODE 1). The hub relays `sealed` as opaque bytes and only reads the routing fields (`origin_blind`, `to[].node_id`, `captured_at`). `sealed = crypto_box_seal(json, receiving vault_pub)` with `json = {"origin":"https://shop.example","storage_state":{...}}`. `origin` is normalised per section 0 and `SHA-256("pv1|site|"||origin)` must equal `origin_blind` (receiver check). Compatibility: a bare Playwright `storage_state` (older sibling) is accepted and its origin is taken from `origins[0].origin` when present (it is absent when the page used no localStorage, which is why the field was added).

## 8. Step-up proof (no email, no 2FA fallback)
`stepup_sig = B64(crypto_sign_detached(UTF8("pv1|stepup|") || nonce_bytes, signSecretKey))`; proves the caller can derive UVK (passphrase/recovery code/device) without exposing it. Hub verifies with `pv_state.sign_pub`.

## 9. Versioning
`v` appears in: blob header byte (0x01), payloads (`"v":1`), roster (`v:1`), challenge (`v:1`). A reader that sees a higher `v` refuses and shows "update required". Wrap `params.alg` names the KDF. Future algorithms add new `kind`/`alg` values; they do not reinterpret v1 bytes.

## 10. Test vectors (builders MUST fill; commit as `docs/specs/pvault-vectors.json`, all of browser/hub/node tests load it)

Deterministic inputs (hex, 32 bytes each unless noted):

| Name | Input |
|---|---|
| `uvk` | `000102...1f` |
| `ik` | `202122...3f` |
| `user_id` / `item_id` / `type` / `version` | `u_test` / `AAAAAAAAAAAAAAAAAAAAAA` / `login` / `3` |
| `nonce` (24 B, test-only fixed) | `404142...57` |
| `passphrase` / `salt` (16 B) | `correct horse battery staple` / `606162...6f` ; params 64 MiB, ops 2 (test floor) |
| `prf_output` / `cred_id` | `808182...9f` / `Y3JlZC1pZA` |
| `recovery_raw` (20 B) | `a0a1a2...b3` |
| `node_seed` (X25519 box seed) | `c0c1c2...df` |
| `sign_seed` | `HKDF(uvk,"pv-sign-v1")` |
| `origin` | `https://Shop.Example:443/login?x=1` -> `https://shop.example` |

Expected outputs (filled by the browser implementation, libsodium 1.0.22 sumo; machine readable copy: `docs/specs/pvault-vectors.json`, which the browser test regenerates with `VECTORS_WRITE=1`). Extra fixed inputs: `wrap_id` = `BBBBBBBBBBBBBBBBBBBBBB`, the same fixed 24 byte `nonce` is used for every blob below, roster `ts` = 1760000000, one roster node `{id:"n_1", pub = crypto_box_seed_keypair(node_seed).publicKey}`, item AAD type `login` version 3 (the payload shape is irrelevant to the vector). The AAD version is the version the hub STORES (N+1 of the client PUT). The HKDF output was cross-checked against WebCrypto HKDF-SHA256 (empty salt). **Go (hub, node) must reproduce every value; the browser has not seen a second implementation yet.**

| Vector | Expected |
|---|---|
| `sign_seed` = HKDF(uvk,"pv-sign-v1") (hex) | `7f7048fcba4904c1ff289270c82650e63135cf57e936d6d196cf67eb3ffb22ed` |
| item payload blob (padded JSON `{"v":1,"name":"K","value":"V","notes":""}`) | `AUBBQkNERUZHSElKS0xNTk9QUVJTVFVWV0EDG4scV9H9GR-CXcZZwG7beeWVt3t3Jha743msE-t85V8kwF7v3n12cfWtPujNG_v522_nQLuf5zLFT0otRRq-fzVHmvwETIbbigoNL41-jCEZ96WK_ksEhCzvVV280ufYnqObJ9WV6ig1IJoRUljdFOxMofisKy7S1FnhuBc2ux7_o9Lua2vyxAT-WWfab_P9BKhPtGRz7OhDCSC6ZsuJRe7E8INC7ENIMizuz_SiQ9Rs0mWBwTgtSvQIzHmdjXMJCrtfZwLBI3A1hwSuLZOjjGmbVCw_1HBZMi_BiO9zv9rtBVkvKeJ4yg15HKQoKqIYcUITYlwXVQfeUFh4-1zOcrqPCSf3kxvL5yaZMe_2` |
| wrapped_ik | `AUBBQkNERUZHSElKS0xNTk9QUVJTVFVWV_QYJ1P0xV8xp92tlYOxS72ii5_3J2xlrVIIx341OR2v-he1zqd90_ZH_7-slhclkQ` |
| passphrase wrapKey (hex) | `9222c82ef6159922a1961554cc82bf6397d7380da52388e2afc3885b26c42eaf` |
| passphrase wrapped_uvk | `AUBBQkNERUZHSElKS0xNTk9QUVJTVFVWV_uA9hG_LPvl-66qohkhJ_lDtjqc8bR-RxARzetZwyVItjC0h6oxzE47AEiowH4TUg` |
| passkey wrapKey (hex) | `21f554557a44d42c60cae582af12b98a17dd995de50af5d0f52b04752d1ce407` |
| recovery code (Crockford) | `M2GT-58X4-MPKA-FA59-NANT-SBDE-NYRB-3CNK` |
| recovery wrapKey (hex) | `138e89f7082dffd141c7bc6db37f7558e242fba525ff50fc459f82fc351a4dc7` |
| sign_pub | `X8cxiMbZdrjwrPvnY00NcKhCJNyEC56C-oToQ-xWaa0` |
| inbox_pub | `B1MmOymd6lcPdCEwOIGveVmP75N441Zk28ETsByGkg0` |
| BK (hex) | `9171d35ebc151cd8802a3647bd4e216c40e53c4c4dd91c0fac1ba531e80ce900` |
| blind_site for `https://shop.example` | `PTVsToH9Cw57QBYgHSi0H3cmDMOeW8gwXi8aOdZsB6c` |
| node_pub / fp (computed from node_seed) | `Ek5MoKWu0MgH7L2Ivl46pMD1FJmCOHWfuQps_8iBhV0` / `K4WC-MUJX-QJJX-UQAV-ZURJ-6INY-HDRK-3RRZ` |
| roster canonical string | `{"inbox_pub":"B1MmOymd6lcPdCEwOIGveVmP75N441Zk28ETsByGkg0","nodes":[{"fp":"K4WC-MUJX-QJJX-UQAV-ZURJ-6INY-HDRK-3RRZ","id":"n_1","pub_b64":"Ek5MoKWu0MgH7L2Ivl46pMD1FJmCOHWfuQps_8iBhV0"}],"ts":1760000000,"user_id":"u_test","v":1}` |
| roster sig | `oxkDqKsrm0rW0PQkZpmyZ2ixwnRcwZQZfn44fnWN60afqZ0mwAonNly8g8hmSQrgoOetQ_SnFqRpMWozhadFDw` |
| grant message / sig (`grant_message`, `grant_sig`; inputs `grant_node_id`, `grant_sealed_ik_hex`) | in `pvault-vectors.json`; Go and browser both verify |
| recover set_pin message / sig (`recover_set_pin_message`, `recover_set_pin_sig`; inputs `recover_id`, `recover_ts`, `recover_sealed_request_hex`) | in `pvault-vectors.json`; Go and browser both verify |
| sealed_ik: Go and browser must each open the other's output (random, so test is round trip, not byte equal) | n/a |

Negative vectors: wrong AAD (each field), flipped version byte, truncated blob, passphrase params below floor, non-canonical base64 (`+`, `/`, `=`), roster with unsorted keys, roster `ts` rollback.
