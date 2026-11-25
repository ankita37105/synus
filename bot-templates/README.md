# Bot templates (built-in gallery)

This folder holds the starter bots that every Synus hub shows in its template
gallery. Each file is one bot packaged in the open `synus.bot/v1` JSON format:
its name, look, instructions, playbook memories, suggested skills, connectors and
routines. Anyone can read, copy, edit or import these files.

The format and every field limit are described in
[docs/specs/BOT-TEMPLATES.md](../docs/specs/BOT-TEMPLATES.md).

## Adding or changing a template

1. Create `<slug>.json` here. The file name must equal the template's `slug`
   (`[a-z0-9-]`, up to 48 characters), and `format` must be `synus.bot/v1`.
2. Stay inside the limits in the spec (name <= 40, label <= 24,
   description <= 280, instructions <= 8000, memories <= 30, and so on).
3. Every entry in `skills` must be an existing skill slug: the `name:` in the
   frontmatter of a `SKILL.md` under `agent/overlay/skills/`. Every entry in
   `connectors` must be an `"id"` in `connectors-catalog/catalog.json`.
4. Routines use a 5-field cron expression and a short human `when` text that
   says the same thing. Installed routines always start disabled.
5. Copy the folder into the hub's embedded copy:
   `cp bot-templates/*.json engine-go/internal/templates/gallery/`
   (or run `go generate ./internal/templates/` from `engine-go`).
6. From `engine-go`, run `go test ./internal/templates/`. It parses and
   validates every template and fails if the two copies drift apart.

## Rules

- **No secrets**: no API keys, tokens, passwords, webhook URLs or
  `{{vault:...}}` references.
- **No personal data**: no email addresses, phone numbers or real people's
  names. Memories stay generic ("Prefer bullet lists in summaries.").
- **Original wording**: write every template yourself. Do not copy or
  paraphrase another product's templates or marketing text.
- Every template says plainly what it does and that it asks before it sends,
  posts, pays or changes anything on the user's behalf.

## Setup packs

Several starters can be installed together as a setup pack (folders plus bots, every routine
off): see `bot-packs/` and the "Setup packs" section of the spec. A pack refers to a starter by
its slug, so a starter that is removed from this folder must also be removed from every pack.
