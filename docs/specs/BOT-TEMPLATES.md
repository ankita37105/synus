# Bot templates — `synus.bot/v1` (Phase 5)

A template is a bot packaged as an open JSON file. Anyone can read it, edit it, and
import it into any Synus hub (hosted or self-hosted). Templates come from three places:

1. the built-in **gallery** (`bot-templates/*.json` in this repo, embedded into the hub),
2. an **unlisted share link** (`/t/{link}`) made from one of your bots — revocable,
3. an **uploaded file** (the same JSON).

The "New bot" interview in chat produces a template too and installs it the same way.

## What a template never contains

Secrets (API keys, tokens, passwords, private keys, JWTs), vault references
(`{{vault:...}}`), webhook URLs with tokens, email addresses and phone numbers in
memories, the user's server ids, files, and chat history. Export scans for these:
hard secrets **refuse** the export (the user edits the bot first), personal data is
**stripped** and listed back to the user.

Imported text (instructions, memories, routine prompts) is someone else's text. The
install review shows it as untrusted plain text before anything is created, imported
memories are stored with source `template` (lower trust than anything the user wrote),
and routines are always created **disabled**.

## Manifest

```json
{
  "format": "synus.bot/v1",
  "slug": "daily-brief",
  "name": "Daily Brief",
  "label": "Briefing",
  "description": "One short morning note: today's calendar, what changed overnight, and what needs you.",
  "category": "Personal",
  "author": "Synus",
  "look": { "shape": "spark", "color": 3 },
  "instructions": "You write one morning brief a day ...",
  "memories": [
    { "kind": "preference", "text": "Keep the brief under 200 words." }
  ],
  "skills": ["inbox-triage"],
  "connectors": ["google-calendar"],
  "routines": [
    {
      "name": "Morning brief",
      "prompt": "Write today's brief.",
      "cron": "0 8 * * 1-5",
      "when": "Weekdays at 8:00",
      "quiet": false
    }
  ]
}
```

| Field | Rules |
|---|---|
| `format` | must be `synus.bot/v1` |
| `slug` | optional; `[a-z0-9-]{1,48}`; gallery templates must have one (it is their id) |
| `name` | required, 1..40 chars |
| `label` | optional role chip, <= 24 chars |
| `description` | optional, <= 280 chars |
| `category` | optional: `General`, `Sales`, `Marketing`, `Support`, `Engineering`, `Ops`, `Personal` |
| `author` | optional display name, <= 60 chars (never an email) |
| `look.shape` | `orb square blob spark diamond hex petal ring` |
| `look.color` | 1..10 (palette `--av-1..10`) |
| `instructions` | required, <= 8000 chars |
| `memories[]` | <= 30; `kind` in `fact decision preference note`; `text` <= 500 chars |
| `skills[]` | <= 20 skill slugs (the `name` in a skill's frontmatter under `agent/overlay/skills`) |
| `connectors[]` | <= 12 connector catalog ids (`connectors-catalog/catalog.json`) |
| `routines[]` | <= 8; `name` <= 60, `prompt` <= 2000, `cron` 5-field, `when` <= 60 (human text), `quiet` bool |

Unknown fields are ignored on import and dropped on export. Unknown skills and
connectors are kept in the manifest but reported (`unknown_skills`, `unknown_connectors`).
Max file size: 256 KB.

## Playbook memories

Export includes only **playbook** memories: current memories with the tags `playbook`
and `bot:<bot id>` (or the explicit `memory_ids` the user picks in the share flow).
Installed memories get the tags `playbook`, `bot:<new bot id>` and
`template:<slug-or-name>`, source `template`. (Phase 4 adds real per-bot memory
scope; then the tag filter becomes a scope filter.)

## Hub API

All `/api` routes are session-authenticated unless marked public. Errors use the usual
`{"error": {"code", "message"}}` shape.

| Route | What |
|---|---|
| `GET /api/templates/gallery` | `{templates: Manifest[]}` — the built-in starters |
| `POST /api/bots/{id}/template` | export a bot. Body (all optional): `{memory_ids: [], skills: [], connectors: [], routines: true, description, category}`. 201 `{template: SavedTemplateView, stripped: Finding[]}`. 422 `secret_found` with `error.findings: Finding[]` when a hard secret is found. Re-exporting the same bot updates its existing template (same id, same link). |
| `GET /api/templates` | `{templates: SavedTemplateView[]}` — what I have shared |
| `GET /api/templates/{id}` | one `SavedTemplateView` |
| `DELETE /api/templates/{id}` | delete (also kills its link) |
| `POST /api/templates/{id}/link` | create (or return the existing) unlisted link: `{link_id, url}` |
| `DELETE /api/templates/{id}/link` | revoke the link (the old URL 404s at once) |
| `POST /api/templates/preview` | body `{slug}` \| `{link_id}` \| `{manifest}` → `Review` (nothing is created) |
| `POST /api/templates/install` | body `{slug}` \| `{link_id}` \| `{manifest, source?: "file"\|"chat"}`, optional `name` override → 201 `InstallResult` |
| `POST /api/templates/propose` | the New-bot interview: body `{job, when?, apps?: [], name?}` → `{manifest, based_on?: slug}` (deterministic, no LLM) |
| `GET /api/t/{link}` | **public**, rate limited: `{manifest, updated_at}`; 404 when revoked |
| `GET /t/{link}` | **public**: with `Accept: application/json` or `?format=json` the raw manifest (download); otherwise the web app's read-only page |

Views:

```ts
SavedTemplateView = { id, bot_id, name, link_id: string|null, url: string|null, manifest: Manifest, created_at, updated_at }
Finding = { field: string, reason: string }   // field: "instructions" | "memories[3]" | "routines[0].prompt" ...
Review = {
  manifest: Manifest,                 // normalised
  source: "gallery"|"link"|"file"|"chat",
  connectors: { id, name, connected: boolean, known: boolean }[],
  unknown_skills: string[],
  stripped: Finding[],                // what the scanner removed on the way in
  warnings: string[]
}
InstallResult = Review & {
  bot: BotView,                       // same shape as GET /api/bots/{id}
  install_id: string,
  memories_added: number,
  routines: { name, cron, when, enabled: false, created: boolean }[],
  missing_connectors: { id, name }[]  // still to connect
}
```

`routines[].created` is false when the hub has no routines support yet (Phase 2); the
suggested routines are then kept on the install record.

## Setup packs — `synus.pack/v1` (Phase 7)

A setup pack installs a small team at once: a few bot folders and a list of bot templates,
each placed in a folder. It is an open JSON file like a template.

```json
{
  "format": "synus.pack/v1",
  "slug": "founder-ops",
  "name": "Founder ops",
  "description": "A chief of staff, an inbox triager, a morning brief ...",
  "author": "Synus",
  "folders": [{ "name": "Founder desk" }, { "name": "Shipping" }],
  "bots": [
    { "folder": "Founder desk", "template": "chief-of-staff" },
    { "folder": "Shipping", "bot": { "format": "synus.bot/v1", "name": "My bot", "instructions": "..." } }
  ]
}
```

| Field | Rule |
|---|---|
| `format` | must be `synus.pack/v1` |
| `slug` | optional; lowercase letters, digits, dashes, up to 48. Gallery files: must equal the file name. |
| `name` | 1 to 40 characters |
| `description`, `author` | up to 280 / 60 characters |
| `folders` | up to 8, each `{name}` of 1 to 40 characters; names are unique ignoring case |
| `bots` | 1 to 12 entries. Each has exactly one of `template` (the slug of a built-in starter) or `bot` (an inline `synus.bot/v1` object, all the manifest rules above apply), and an optional `folder` that must be one of `folders` (ignoring case; empty or missing = no folder). |

The file is at most 1 MB. Unknown fields are ignored. A `template` reference only ever
names a starter that ships with the hub, so a pack cannot make a hub fetch anything.

**Safety (same as single templates).**
- Every bot goes through the secret scanner on the way in: keys, tokens, webhook URLs and
  the like are redacted and listed in `stripped`; personal data is removed. Nothing a pack
  says is run: instructions, memories and routine prompts are stored as data.
- The review (`preview`) lists every folder, every bot, every routine with its schedule and every
  connector before anything is created. It is read-only.
- Every routine is created **disabled**. Installing a pack never switches anything on.
- On export, the scanner refuses the whole pack when any bot holds a hard secret (422
  `secret_found`); server ids and names are scrubbed.

**Install.** `InstallPack` first reviews and scans the whole pack: an invalid bot stops the
install before anything exists. It then creates each folder (a folder with the same name,
ignoring case, is reused, so installing twice does not duplicate folders) and each bot in
its folder, in order, with its playbook memories and disabled routines, plus one install
record per bot (source `gallery` with the starter slug for `template` entries, `file` for
inline bots). After the first bot starts, the install is not one transaction: if a bot
fails, the hub stops and reports which bots were created (they are kept; none is half
made) and which was not. Running the pack again continues safely because folders are
reused.

**Gallery.** Built-in packs are `bot-packs/*.json` at the repo root, embedded in the hub
(`engine-go/internal/templates/packgallery/`, refreshed with `go generate`). Starters:
`founder-ops` (chief of staff, inbox triage, daily brief, weekly recap, release watcher) and
`ops-bot` (Ops Bot, release watcher, docs auditor). `ops-bot` is also a new starter template:
health, disk, backup and certificate checks that post only when something needs attention
(its routines are quiet and start disabled).

**Routes.**

| Route | What |
|---|---|
| `GET /api/templates/packs` | `{packs: Pack[]}` — the built-in packs, every `template` reference resolved into `bot` (the reference is kept in `template`) |
| `POST /api/templates/packs/preview` | body `{slug}` \| `{manifest}` (a pack) → `PackReview`; nothing is created |
| `POST /api/templates/packs/install` | same body → 201 `PackInstallResult`. 409 `too_many_bots` / `too_many_folders` before anything is created. 500 `pack_install_failed` when it stopped part way: `error.failed_bot`, `error.failed_index` and `error.created` (a `PackInstallResult` of what exists). |
| `POST /api/bot-folders/{id}/pack` | export a folder (up to 12 bots, not archived) as an inline pack: `{pack, stripped}`. 422 `secret_found`; 400 `invalid_template` when the folder is empty; nothing is saved. |

```ts
PackReview = {
  pack: Pack,                          // normalised, templates resolved into bot
  source: "gallery" | "file",
  folders: { name, exists: boolean }[],        // exists: a folder of that name is reused
  bots: (Review & { folder: string, template?: string })[],
  connectors: { id, name, connected, known }[], // every connector, once each
  routines: number,                    // how many routines would be added (all off)
  stripped: Finding[], warnings: string[]
}
PackInstallResult = {
  pack: Pack,
  folders: { id, name, created: boolean }[],
  bots: { folder, folder_id, bot: BotView, install_id, memories_added,
          routines: { name, cron, when, enabled: false, created }[], missing_connectors }[],
  missing_connectors: { id, name }[],
  warnings: string[]
}
```

The hub sends the usual `bot_update` and `bot_folder_update` events for everything created.
