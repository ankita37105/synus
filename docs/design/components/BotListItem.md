# BotListItem

`web-panel/src/lib/components/bots/BotListItem.svelte` (design system v2, Phase 0, not wired into screens yet)

## Problem

The bot-first sidebar lists bots, not chats. Each row has to show who the bot is, whether it is working or needs
you, what it said last and when, and whether you have unread messages, in one calm 56px line pair. The same row
also has to collapse into an avatar-only rail.

## Existing patterns

- `ThreadListItem.svelte`: old chat row (link, `aria-current`, `Dot` for running/waiting, hover reveal). We keep its
  `bg-hover` / selected rhythm and sr-only status text.
- `.shimmer` (app.css) for "Working…", already reduced-motion aware.
- `Badge.svelte` soft pills: the label chip uses the same soft-fill look, at `text-micro` and 16px height.
- `BotAvatar.svelte` (v2) carries the status dot and unread dot on the avatar.
- `$lib/util/time.ts` (`ms`, `dayBucket`) for the clock.

## Props

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `bot` | `BotSummary` | required | name, label, look, status, preview, lastAt, unread |
| `selected` | `boolean` | `false` | sets `aria-current="page"` and `bg-active` |
| `href` | `string` | – | renders an `<a>` |
| `onclick` | `(e: MouseEvent) => void` | – | renders a `<button>` when there is no `href`; neither = plain `<div>` |
| `compact` | `boolean` | `false` | rail mode: 44px avatar-only button, name in a tooltip and `aria-label` |
| `now` | `Date` | `new Date()` | reference time for the row clock (tests, kit) |
| `class` | `string` | `''` | extra classes on the root |

Module exports (reused by `ChannelListItem` and `BotTile`): `rowTime(v, now?)` ("1:55 PM" today, "Yesterday",
weekday within 6 days, else "Mar 4"), `unreadText(n)` (9+ cap), `STATUS_TEXT`.

## Variants

- **Full row**: avatar md (40px) with status + unread dot, name, optional label chip, right-aligned time, one-line
  preview, unread count badge.
- **Compact** (rail): avatar only, `h-11 w-11`, tooltip on hover/focus.

## States

| State | Look |
| --- | --- |
| Default | transparent, `hover:bg-hover` |
| Selected | `bg-active`, `aria-current="page"` |
| Unread | name `font-semibold`, time `text-fg-2`, accent count pill (`bg-accent text-on-accent`, "9+" cap) |
| Running | avatar status; preview, or `Working…` shimmer when there is none |
| Waiting | "Needs you" in `text-waiting` before the preview |
| Error | "Failed" in `text-danger` before the preview |
| Offline | whole row `opacity-60`, sr-only "Offline" |
| Empty | "No messages yet" in `text-subtle` |

The accent is used only for the unread count. That is the one place a row asks for attention.

## Tokens used

`bg-hover`, `bg-active`, `bg-raised` (chip), `bg-accent`, `text-on-accent`, `text-fg`, `text-fg-2`, `text-muted`,
`text-subtle`, `text-waiting`, `text-danger`, `bg-inverse`/`text-on-inverse` (rail tooltip), `rounded-card`,
`rounded-ctl`, `rounded-full`, `text-micro`, `text-sm`, `text-meta`, `z-popover`, `duration-fast`, `--avatar-md`
(via BotAvatar).

## Accessibility

- A link or button, so it is keyboard reachable. The focus ring is the global `:focus-visible` ring.
- `aria-current="page"` on the selected row.
- Status is never colour-only: "Needs you" and "Failed" are visible text, "Working:" and "Offline" are sr-only, and the unread
  count is read as "3 unread".
- Compact rows carry `aria-label="Name, status, N unread"`. The visual tooltip is `aria-hidden`.
- Rows are 56px tall and compact buttons are 44px, so they meet the touch target size.
- Shimmer and transitions respect `prefers-reduced-motion` (global rule in app.css).

## data-testid

`bot-row` (root, with `data-status`, `data-selected`, `data-compact`), `bot-row-name`, `bot-row-label`,
`bot-row-preview`, `bot-row-unread`.

## Open questions

- Phase 1 needs a right-click / long-press "more" menu (pin, move to folder, hide). Not built.
- Should the time and the unread badge swap in a row that is running and has unread messages? (Today both show.)
- `rowTime` uses the browser locale. Do we want a fixed 24h option?
