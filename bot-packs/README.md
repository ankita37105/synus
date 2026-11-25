# Setup packs (built-in gallery)

Each file here is one setup pack in the open `synus.pack/v1` format: a name, a
description, some bot folders and a list of bots, each placed in a folder. A bot
is either `{"template": "<starter slug>"}` (a starter from `bot-templates/`) or
`{"bot": {...}}` (an inline `synus.bot/v1` template).

The format and limits are described in
[docs/specs/BOT-TEMPLATES.md](../docs/specs/BOT-TEMPLATES.md) ("Setup packs").

## Adding or changing a pack

1. Create `<slug>.json` here. The file name must equal the pack's `slug`.
2. Every `template` must be the slug of a file in `bot-templates/`, and every
   `folder` must be listed in the pack's `folders`.
3. Copy the folder into the hub's embedded copy:
   `cp bot-packs/*.json engine-go/internal/templates/packgallery/`
   (or run `go generate ./internal/templates/` from `engine-go`).
4. From `engine-go`, run `go test ./internal/templates/`.

Installing a pack creates the folders and every bot. Every routine starts
disabled. No file may hold a secret, a server id or personal data.
