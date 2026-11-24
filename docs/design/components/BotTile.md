# BotTile

`web-panel/src/lib/components/bots/BotTile.svelte` (design system v2, Phase 0)

## Problem

Pinned bots are the ones you talk to most. They get a big, friendly tile at the top of the sidebar, three across in
the 300px sidebar and four across on a 375px phone, so you can jump to one with one tap.

## Existing patterns

- BotListItem states (selected, unread, offline dimming) and its `STATUS_TEXT` and `unreadText` exports.
- BotAvatar for the shape, status dot and unread dot.
- `--tile` / `w-tile` (76px) from tokens v2.

## Props

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `bot` | `BotSummary` | required | |
| `selected` | `boolean` | `false` | `bg-raised` rounded plate, `aria-current="page"` |
| `href` | `string` | – | `<a>` |
| `onclick` | `(e: MouseEvent) => void` | – | `<button>` without `href` |
| `avatarSize` | `'lg' \| number` | `48` | `'lg'` = 64px |
| `class` | `string` | `''` | |

## Variants

48px avatar (the default, which keeps the row calm) or `lg` 64px.

## States

Default, hover (`bg-hover`), selected (`bg-raised`, chip goes `bg-active`), unread (bold name and the avatar's unread
dot), offline (`opacity-60`), and running / waiting / error through the avatar status.

## Tokens used

`w-tile`, `rounded-lg`, `bg-hover`, `bg-raised`, `bg-active`, `text-meta`, `text-micro`, `text-fg`, `text-muted`.

## Accessibility

- `aria-label="Name, Label, Status, N unread"` (the visible name and chip are `aria-hidden` to avoid a double read),
  and `title` holds the full name when it is truncated.
- 76px wide by about 90px tall, so it is well over 44px.
- Wrap the tiles in `role="list"` / `listitem` (as the kit does) so screen readers announce "Pinned bots, 3 items".

## data-testid

`bot-tile` (with `data-status`, `data-selected`).

## Open questions

- Drag to reorder pinned bots (Phase 1).
- Should more than 3 or 4 pins scroll sideways or wrap to a second row?
