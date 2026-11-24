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
