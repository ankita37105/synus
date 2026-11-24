# BotSettings (+ LookPicker, ChipInput)

Files: `web-panel/src/lib/components/bots/settings/` — `BotSettings.svelte`, `LookPicker.svelte`,
`ChipInput.svelte`, `BotSettings.test.ts`. Kit: `/dev/kit#BotSettings` (`routes/dev/kit/sections/08-BotSettings.svelte`).

## Problem

Today one agent has a name and avatar (`AgentIdentityForm`), and model, server, permissions and memory are
spread over several settings pages. In the bot-first shell every bot owns these, and the user edits them in
the right panel next to the chat (GROK-BOT-REFERENCE 3c), so all of a bot's settings must fit one 360px
column, read calmly, and still look right when the panel is widened or shown as a page.

## Existing patterns reused

- `AgentIdentityForm`: avatar preview beside the name; shape/colour as radio groups with `radioKeys`.
- Composer model picker: `Menu` with a pinned search box (`data-menu-search`), Auto on its own row first,
  `menuitemradio` rows with a check.
- Composer server picker / `NodePicker`: Auto, Synus cloud, then servers with an online dot.
- `PermissionsSection` / `ModelsSection`: titled groups with a one-line explanation.
- Primitives: `Input`, `Textarea`, `Segmented`, `Button`, `Menu`, `agent/Switch`, `Icon`, `BotAvatar`.

## Props

### BotSettings

| Prop | Type | Notes |
| --- | --- | --- |
| `bot` | `BotDetail` | Source of truth. A new object (e.g. the saved copy) resets the draft. |
| `models` | `{ id; label; hint? }[]` | An `id: 'auto'` entry is ignored; Auto is always first. |
| `servers` | `{ id; name; online }[]` | Offline servers stay pickable, marked Offline, with a note. |
| `onsave` | `(bot: BotDetail) => void` | Called with the cleaned bot only when valid and dirty. |
| `onarchive` | `() => void` | Parent confirms. |
| `onshare` | `() => void` | "Share as template". |
| `saving` | `boolean` | Save button spinner, Cancel disabled. |
| `error` | `string` | Save failure, shown as an alert (in the save bar when dirty). |
| `class` | `string` | |

Module exports (pure, tested): `toDraft`, `validate`, `applyDraft`, `money`, `NAME_MAX` (40), `LABEL_MAX` (24),
`INSTRUCTIONS_MAX` (8000), `BUDGET_MAX` ($100,000), `AUTO_MODEL`, types `BotDraft`, `ModelOption`, `ServerOption`.

Save mapping: name/label/instructions trimmed; empty label and rules → `undefined`; model `auto` →
`undefined`; `placement` is `'Auto' | 'Cloud' | <server name>`; budget text → `budgetCents` (empty → `undefined`).

### LookPicker

`look: BotLook` (bindable), `onchange?(look)`, `compact?` (hides the visible headings), `id?`, `class?`.

### ChipInput

`label`, `values: string[]` (bindable), `hint?`, `placeholder?`, `maxLength?` (120), `max?` (50),
`tone?: 'neutral' | 'danger'`, `onchange?`, `testid?`.

## Variants

- **Panel (360px):** one column; each section is heading + one-liner, then fields.
- **Wide (≥ 640px container):** a container query puts the section heading in an 11rem left column.
- **LookPicker alone:** shape grid (8) and colour grid (10), both auto-fill so they wrap evenly at any width.

## States

- Clean: no save bar. Dirty: sticky Save / Cancel bar at the bottom of the scroll container.
- Invalid: inline message under the field (`aria-invalid`, `aria-describedby`); Save focuses the first bad
  field and the bar says "Fix the highlighted fields to save."
- Saving: Save shows a spinner and "Saving…". Error: `role="alert"` message.
- Spend: bar is accent, amber at ≥ 80%, red at ≥ 100%; no budget → "no budget set" and no bar.
- Look picker: closed by default; the avatar button (or "Change look") opens it inline.

## Tokens

Surfaces `bg`, `surface`, `raised`, `hover`, `active`; text `fg`, `fg-2`, `muted`, `subtle`; `border`,
`border-strong`, `input-border(-hover)`; `accent`, `accent-soft`, `waiting`, `danger`, `danger-soft`, `done`;
`--av-1..10` via `BotAvatar`; radii `ctl`, `md`, `card`, `full`; `--sp-4..6`; `z-sticky`; `text-micro`, `meta`.

## Accessibility

- Every field has a visible `<label>` (Model / Runs on triggers use `aria-labelledby` label + value).
- Shape and colour are `role="radiogroup"` with roving tabindex; Arrow keys / Home / End move and select.
- Notifications is a `role="switch"` with the full sentence as its name.
- Memory and Reviewer are `Segmented` (`aria-pressed` buttons in a labelled group).
- Errors and hints are tied with `aria-describedby`; the instructions counter is described, not live.
- Chips: each has a "Remove <entry>" button; Backspace in the empty box removes the last chip.
- Budget bar is `role="meter"` with a text value.

## Open questions

1. `placement` holds a server **name** (per `BotSummary` comment); an id would survive renames.
2. `BotDetail` has no "last updated" time — the reference shows "Last updated …" under the footer.
3. Should Archive confirm inside BotSettings, or (as now) leave it to the parent?
4. Instructions max (8000) and budget max are guesses; the hub should own the real limits.
5. Segmented does not take `aria-describedby`, so the Memory / Reviewer explanation is adjacent text only.
6. Does the reviewer cost note need a live estimate (calls/month) once usage data exists?
