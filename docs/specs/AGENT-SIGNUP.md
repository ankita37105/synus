# Agent signup with a generated password (contract)

Goal: a Synus agent (main agent or subagent, on any server) can create an account on any website the task
needs, including sites that ask for a password, and the new login lands in the user's Private Vault
(Settings -> Vault) with website, username/email and password, reusable by every agent later. Several
accounts per site are normal.

The model never sees the password: the tool generates it, types it into the page and saves it.

## 1. Agent tool: `browser_vault` action `create_login`

Args:
- `username` (required): the email or username used for the signup (not a secret).
- `url` (optional): must match the origin of the agent's current page, else `origin_mismatch`.
- `label` (optional): default `<host>` or `<host> - <username>` when the user already has a login on that site.
- `purpose` (optional, <=200 chars): why the account exists; saved as the item's notes.
- `length` (optional 8-64), `symbols` (optional bool): hints for the generator; site rules win.
- `replaces` (optional): the handle of an earlier `create_login` in this task for the same site
  (for example the site rejected the password). The vault replaces that unconfirmed login instead of adding one.
- `fill_username` (optional bool, default true): also type `username` into the form's empty username/email field.

Behaviour (agent process, `tools/browser_vault_signup.py`):
1. Origin = agent's current page origin (same checks as `_save_generated_login`).
2. Snapshot the page's form controls (reuse `vault_login_classifier` JS snapshot), classify with
   `agent/vault_signup_classifier.py` -> username/email field, new-password field(s), confirm field(s),
   their `minlength`/`maxlength`/`pattern`/`passwordrules` attributes.
3. Generate with `agent/password_rules.py` `generate_password(origin, passwordrules=..., minlength=..., maxlength=...,
   pattern=..., length=..., symbols=...)` (secrets module; per-site quirks from Apple's
   password-manager-resources `password-rules.json`, MIT, vendored).
4. `register_vault_redaction_value(password)` BEFORE anything else.
5. Save first: `broker.save_login(origin, username, password, label, replaces=..., signup=True, notes=purpose)`. The agent
   never picks a signup id: `signup=True` only says "this is an agent signup", vaultd generates the id.
6. Fill new-password + confirm fields (and username if asked) in the agent's page over CDP with real input events.
7. Keep the password in a per-task in-memory cache for 30 min (for `fill_new_password`), never on disk.
8. Return JSON: `success, saved, handle ("p_..."), origin, username, label, filled: {passwords: n, username: bool},
   rules_used (text, no password), next`. Never the password.

Errors: `origin_mismatch`, `no_password_field` (still nothing saved), `username_required`, backend errors as today.

## 2. Agent tool: `browser_vault` action `fill_new_password`

Args: `handle` (from `create_login` in this task). Refills the cached password into the current page's
new-password/confirm fields (same origin only). After 30 min or a restart: `expired` -> use `login` with the handle.

## 3. vaultd (`link/internal/vaultd`)

- `save_login` gains optional `replaces` (`p_<id>`), `signup` (bool), `notes`. A `signup_id` argument is still accepted but
  IGNORED (compatibility).
  - **Signup id is a secret the hub never sees.** `signup:true` on a NEW record makes vaultd draw a fresh `signup_id`
    (16 random bytes, base64url) from its own randomness: not the pending id, not the inbox row id, not a peer row id
    (the hub sees all of those). `signup:false`/absent: no signup id at all (inbox and peer payloads omit it, the
    result has no `signup_id`; the browser then uses the normal review flow). The id travels only inside the inbox box
    (sealed to the browser) and the peer boxes (sealed to the other servers). The result carries `signup_id` only when set.
  - `signup_rev`: a record with a signup id has a revision, 1 on creation and +1 on every replace; it is in the inbox
    payload and the peer payload (only together with `signup_id`). The browser applies a version only when its rev is
    greater than the one it holds, so a late-arriving older inbox row can never restore a rejected password.
  - `replaces` names a pending record on this node with the same origin and username: overwrite its password
    (keep id, keep the stored signup id and bump the rev), re-queue the inbox message under a NEW inbox row id (the hub
    drops a row id it already holds). A replace never invents a signup id. A record that came from another server
    (`source:"peer"`) cannot be replaced (`bad_request`, "that login came from another server"). Otherwise `bad_request`.
  - `replaces` after the user imported it: the pending twin is gone (the same login was synced). If the call's own
    `origin` + `username` match a synced login item that carries a `signup_id`, vaultd creates a new pending record under
    the same handle with that signup id and rev = the item's `signup_rev` + 1 (absent = 0), so the password change
    still reaches the vault. Otherwise `bad_request`. `notes` (<=500 chars) stored and sent in the inbox payload.
- Dedupe: once a synced (user-imported) login item with the same origin, username AND password exists on the node, the
  matching pending record is shredded (on item put and on `list`), so `list` never shows the same login twice. A pending
  record with another password than the synced item is a newer or different credential and stays (the agent's handle
  must keep working); this applies to put, list, sweep and peer deliveries.
- Peer delivery: after `save_login` (new or replace) and after each roster change, vaultd also seals the login to every
  other server in the verified roster and queues `pv.peer {id,to_node,sealed}`; the hub stores it per target server
  (cap 500, 30 days) and delivers it when that server is online. The target opens it with its own vault key, checks the
  sender is in its roster, and stores a pending record (`source:"peer"`, `signup_id`/`signup_rev` kept) that `list` shows like
  any other pending login, so every server can use the new account while the user's vault is still locked. Same
  (origin node, origin, username, `signup_id`) replaces the password. Received logins are not re-sent to the browser inbox and
  not forwarded again. The hub never sees the password. Details: PVAULT-NODE.md 1 (`pv.peer`) and 3.4.
  - The hub does not acknowledge a stored `pv.peer`, so there is no "delivered" state: vaultd sends to every other roster
    server on each save and on each roster arrival. The hub row id is a keyed hash of (pending id, target, version), so
    it keeps one row per version; the `ts` of a delivery is the record's version stamp.
  - Replay memory: the receiver keeps the newest `ts` per (sender node, `signup_id`, or origin+username when there is
    none) in `peerseen.json` (sealed with the data key, 90 days, 20000 entries max). A delivery whose `ts` is not newer
    is acknowledged (so the hub deletes it) but not stored, even when the record is gone since (synced, swept, deleted).
- Sweep: a pending record is only swept after 30 days if a synced copy (same password) exists, else kept (hard cap 365
  days), so an agent-created password is never lost on the server while the user has not unlocked yet. A record that
  came from another server (`source:"peer"`) expires after 90 days even without a synced copy; the origin server keeps
  its own copy for the full 365 days.

## 4. Web inbox (`web-panel/src/lib/vault/inbox.ts`)

- `save_login` payload may carry `signup_id`, `notes`.
- New item: payload keeps `signup_id`, `notes` = given notes (fallback "Saved by your server on <date>"),
  `source: 'agent'`, `source_node`, `created_at`.
- Same origin+username exists AND it is `source: 'agent'` with the same `signup_id` AND the incoming `signup_rev` is greater
  than the item's stored one (a missing or 0 rev never replaces): replace the password directly (old one into
  `previous_passwords`), no review card. Any other existing match: today's review flow.

## 5. Web vault UI

- Logins grouped by website; each account shows username/email, "Added by the agent" + server name + date, password
  reveal/copy. "Add another account" on a website group pre-fills the site.
- While the vault is locked and the inbox has rows: banner "N new logins from your servers are waiting. Unlock to
  save them to your vault." (inbox row count only, nothing decrypted).

## 6. Chat steps

`browser_vault` `create_login` shows as "Creating account" / "Created account", sub `<host> · <username>`;
`save_login` as "Saving login" / "Saved login to vault".

## 7. Prompts and skills

- Creating accounts the task needs is allowed by default (no ask) unless the user's permission rules say otherwise;
  never refuse because a site wants a password: use `create_login`.
- Email: use an address the agent can read (the user's connected mailbox via the gmail tools, an inbox skill, or one the
  user gave). For a second account on the same site with Gmail, a `+tag` alias (`name+site2@gmail.com`) is fine.
- Several accounts per site: when the user asks for another account, create it (different username/email); `list`
  first only to avoid an accidental duplicate.
- CAPTCHA: unchanged (never solve or bypass; ask the user).
