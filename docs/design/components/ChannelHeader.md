# ChannelHeader

File: `web-panel/src/lib/components/channels/ChannelHeader.svelte` · kit: `/dev/kit#Channels`

## Problem
A channel is a group chat of up to 6 bots. Its header has to say who is in the room and which bot answers when
nobody is named, without the noise of a full member list.

## Existing patterns
`PageHeader` (title + actions), `BotAvatar` stack mode (3 minis, or 2 and `+N`), `.meta` for counts, pill chips.

## Props
| Prop | Type | Notes |
|---|---|---|
| `channel` | `ChannelSummary` | name + members |
| `leadId` | `string \| null` | the default answerer; chip hidden when null or not a member |
| `compact` | `boolean` | phone layout: 56px tall, small stack, no lead chip |
| `back` | `Snippet` | slot before the title (phone back button) |
| `actions` | `Snippet` | right side (members toggle, settings) |
| `ontitleclick` | `() => void` | makes avatars + name one button (e.g. open members) |
| `class` | `string` | |

## Variants
Wide (64px, md stack, lead chip from `md` up) · Compact (56px, sm stack, lead named for screen readers only).

## States
With lead / without lead · 1 bot ("1 bot") · many bots (stack shows `+N`) · empty channel (stone placeholder look).

## Tokens
`bg-bg`, `border-border`, `bg-raised` (lead chip), `text-fg`, `text-muted`, `text-meta`, `rounded-card`, `--avatar-sm/md`.

## Accessibility
`<header>`; the stacked avatar is `role=img` labelled "Name: Bot A, Bot B…". The title button has an explicit label
("Launch week, 4 bots. Show members"). Actions are caller-provided buttons and must carry `aria-label`.
Test ids: `channel-header` (`data-compact`), `channel-name`, `channel-count`, `channel-lead`.

## Open questions
- Should the lead chip be clickable (opens "change lead")? Today it is static text.
- The count says "N bots"; add "and you"?
