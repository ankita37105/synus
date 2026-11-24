# ChannelListItem

`web-panel/src/lib/components/bots/ChannelListItem.svelte` (design system v2, Phase 0)

## Problem

Channels (several bots plus you in one room) sit in the same folders as bots. They need the same row rhythm, and they
must still read as "a room, not one bot" at a glance.

## Existing patterns

- `BotListItem` (same layout, reuses its `rowTime` and `unreadText` exports).
- `BotAvatar` `stack` prop for the overlapped member avatars.
- `Icon name="users"` for the member count.

## Props

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `channel` | `ChannelSummary` | required | name, members, preview, lastAt, unread |
| `selected` | `boolean` | `false` | `aria-current="page"`, `bg-active` |
| `href` | `string` | – | renders `<a>` |
| `onclick` | `(e: MouseEvent) => void` | – | renders `<button>` without `href` |
| `compact` | `boolean` | `false` | rail mode: stacked avatars only, tooltip and `aria-label` |
| `now` | `Date` | `new Date()` | clock reference |
| `class` | `string` | `''` | |

BotAvatar gets `look = members[0].look` and `stack = all member looks` (BotAvatar shows 3, or 2 plus a "+N" disc). No `label`: the avatar stays `aria-hidden`, the row text names it.

## Variants

Full row, compact (rail).

## States

Default, hover, selected, unread (bold name, accent count with 9+ cap), working (a member is `running` and there is no
preview: `Working…` shimmer), empty ("No messages yet").

## Tokens used

The same as BotListItem, plus `text-subtle` for the `#` prefix and the member count.

## Accessibility

- The visible `#` is `aria-hidden`. Screen readers hear "Channel ops", "4 members" and "3 unread".
- Compact: `aria-label="#ops, 4 members, 3 unread"`.
- The touch targets and focus ring are the same as BotListItem.

## data-testid

`channel-row` (root, `data-selected`, `data-compact`), `channel-row-name`, `channel-row-preview`, `channel-row-unread`.

## Open questions

- Should the preview show the speaker's name ("Gus: …") from data, or should the component prefix it? Today it comes from data.
- What does a channel need for "needs you"? (Any member waiting?) Not shown yet.
