# Vault login request, agent-created accounts, multiple accounts per site

Status: contract for the 2026-11-18 build. Owners: agent (Python, `agent/`), link + vaultd (Go, `link/`),
web (Svelte, `web-panel/`). The hub relays clarify payloads unchanged (`linkhub.relayEvent`), so it needs no
code change; `docs/SYNUS-API.md` documents the new optional fields.

## Goals (from the owner)

1. When the agent needs an account for a website and the vault has none, it asks the user **in the chat**
   with a login form card (website, name, username/email, password, optional 2FA secret). The user fills it
   once; it is saved in the Private Vault (visible in Settings → Vault) and usable on **all** servers.
2. The agent reuses saved logins instead of asking again.
3. When the agent itself signs up on a website, it saves the new login in the vault automatically.
4. Several accounts per website (e.g. 5 proton.me accounts): the agent can see and pick between them.
5. CAPTCHAs: never solved or bypassed by the agent or third-party solver services. The agent stops and asks
   the user (a clarify) to complete that step, then continues.

## Privacy rule (unchanged, non-negotiable)

The hub never sees a password or 2FA secret. The agent never receives a stored password back from the vault
(`list` returns no values). The only exception, already accepted in PVAULT-NODE 3.4, is a password the agent
itself generated during a signup, which it then passes to vaultd `save_login`.

## 1. Login request card (clarify with a form)

### 1.1 Agent → link (Hermes SSE event `clarify.request`)

Existing fields (`question`, `choices`, `prompt_id`/`request_id`) plus three OPTIONAL fields:

| field | type | meaning |
|---|---|---|
| `form` | string | `"vault_login"` for this card. Absent = a normal clarify. |
| `origin` | string | `https://host[:port]` of the site the login is for (scheme + host only). |
| `suggested_label` | string | default vault item name, e.g. `"Proton – work"` (≤ 80 chars). |

`question` stays a human sentence ("I need a proton.me login to continue the SEO task."). `choices` is empty.

### 1.2 Link → hub → web (`clarify_request` event payload, `ClarifyRequest` in `link/internal/link/protocol.go`)

Same three optional fields, copied through by `emitClarify` (and `syncPending`). Validation in the link:
`form` only `"vault_login"` (else dropped); `origin` must parse as `https://` (or `http://` for localhost)
with no path/query/userinfo (else the three fields are dropped and it stays a plain clarify);
`suggested_label` trimmed to 80 runes.

### 1.3 Web card

When `form === "vault_login"` the chat shows a login card instead of the free-text clarify:
- Website (prefilled from `origin`, read-only), Name (prefilled `suggested_label`, editable, made unique the
  same way Settings does), Username or email, Password (masked, with the existing generator), 2FA secret
  (optional, collapsed).
- Buttons: **Save to vault** and **Skip**.
- If the vault is locked in this browser, the card shows an **Unlock vault** button (reuses the existing
  unlock flow) before the form can be submitted.
- Save: create the login item through the existing vault item code (same as Settings → Vault → add login),
  `scope: 'all'`, `url = origin`. Wait until the create call succeeds.
- Then answer the clarify through the existing respond call (`decision: 'answer'`) with **text** exactly:
  `{"vault_item_id":"<item id>","label":"<label>"}` (JSON, no password). Skip answers the text `skip`.
- The card never sends the password to `/api/tasks/.../respond`.

### 1.4 Agent after the answer

Parse the answer. `skip` → tell the user it cannot continue that step. Otherwise poll vaultd `list` every 2 s
for up to 60 s until an item with that `item_id` appears (the item reaches the server via `pv.put`), then
continue with `login handle=<item_id>`. If it never appears: tell the user the login was saved but has not
reached this server yet (check the server is trusted in Settings → Vault).

## 2. Agent-created accounts (signup)

`browser_vault action=save_login` gains optional `username` and `password` parameters. When `password` is
given, no user prompt is shown: the agent generated it for a signup. The agent registers the password for
output redaction before anything else, then calls vaultd `save_login {origin, username, password, label}`.
Rules for the agent (skill text): generate a strong random password (≥ 20 chars) with a local generator,
type it into the signup form, submit, and call `save_login` **immediately after a successful signup**, before
any other step. Never echo the password in chat or files.

Web inbox: a brand-new login that arrives through the inbox from `save_login` is accepted with
`scope: 'all'` (today `[node_id]`), so the new account works on every server. Existing-item updates keep the
current "pending review" behaviour.

## 3. Multiple accounts per website

- vaultd `list` adds `"username"` (string, may be empty) for `type:"login"` items. Usernames/emails are
  account identifiers, not secrets; passwords, TOTP and notes stay hidden. `"origins"` is already returned.
- Agent `browser_vault action=list` shows username next to label. `login`/`fill` accept `handle` = item id,
  exact label, or `"<username>@<host>"`-style match via a new optional `username` parameter combined with
  `url`: pick the login item whose origins include the url's origin and whose username equals it. Several
  matches without a username → the tool returns the candidate list (labels + usernames) so the agent can ask
  the user with a normal clarify (choices = labels).
- vaultd sessions: a captured session is stored per **(site, item_id)** when the login item is known (login
  op / session_capture with an item), falling back to the old per-site file for legacy records. Applying a
  session for an item never applies another account's session. Existing session files keep working.

## 4. CAPTCHA

No solver integrations. Skill text: when a CAPTCHA or "verify you are human" check appears, stop, ask the
user with a clarify ("Please complete the check on <site>, then reply done"), and continue only after the
answer. Existing SYNUS.md rule "no bypassing CAPTCHAs" stays.

## Tests each owner adds

- link: `emitClarify` copies valid fields and drops invalid ones; vaultd `list` includes username; session
  per item does not leak across two items of the same site.
- agent: request_login parses item-id answer / skip / timeout; save_login with password skips the prompt and
  redacts; list/login with username picks the right item and returns candidates on ambiguity.
- web: unit test for the answer text builder and for choosing the card by `form`.
