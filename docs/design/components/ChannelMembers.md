# ChannelMembers

File: `web-panel/src/lib/components/channels/ChannelMembers.svelte` · kit: `/dev/kit#Channels`

## Problem
The channel's right panel needs a roster: who is in, who leads, add and remove, and a hard cap of 6 bots.

## Existing patterns
`Menu` (pinned `header` search box marked `data-menu-search`), `BotAvatar` sm with status dot, `Badge tone=accent`,
row overflow menu as in `AgentControls`.

## Props
| Prop | Type | Notes |
|---|---|---|
| `members` | `BotSummary[]` | |
| `bench` | `BotSummary[]` | all the user's bots; members are filtered out of the picker |
| `leadId` | `string \| null` | lead row is sorted first and gets a "Lead" chip |
| `cap` | `number` = 6 | |
| `pickerOpen` | `boolean` (bindable) | the add picker |
| `onadd(bot)`, `onremove(bot)`, `onsetlead(bot)` | callbacks | the parent owns the list |

## Variants
None; it fills its container (panel width).

## States
Empty (hint text) · below cap ("Up to 6 bots per channel.") · at cap (add disabled, note in waiting colour, picker
force-closed) · picker: matches / no matches / every bot already added.

## Tokens
`bg-hover` rows, `bg-active` on the more button, `text-subtle` labels, `text-waiting` cap note, `bg-raised` menu.

## Accessibility
Section labelled by its "Members" heading; list `aria-label="Bots in this channel"`. More button labelled
"Options for <name>", `aria-haspopup=menu`, `aria-expanded`. The add button is `aria-describedby` the cap note, so the
reason it is disabled is read out. Picker: search focused on open, arrows move through bots, Enter picks the first
match, Escape closes.
Test ids: `channel-members`, `channel-members-count`, `channel-member` (`data-bot-id`, `data-lead`),
`channel-member-more`, menu items `data-action=make-lead|remove`, `channel-add-member`, `channel-add-search`,
`channel-add-option` (`data-bot-id`), `channel-cap-note`.

## Open questions
- Removing the lead: the parent picks the next lead (the kit picks the first remaining). Ask instead?
- No "You" row yet.
- Removal has no confirm (easy to add back). Add one if bots lose channel memory on removal.
