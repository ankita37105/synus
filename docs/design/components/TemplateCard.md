# TemplateCard

File: `web-panel/src/lib/components/templates/TemplateCard.svelte` · kit: `/dev/kit#Templates`

## Problem
Gallery tile for a ready-made bot: enough to decide (what it does, who made it, what it needs) and one tap to add.

## Existing patterns
Card surface (`bg-surface`, hairline, `rounded-card`), `BotAvatar`, pill chips, stretched-link card.

## Props
| Prop | Type | Notes |
|---|---|---|
| `template` | `BotTemplate` | |
| `variant` | `'grid' \| 'list'` | |
| `added` | `boolean` | "Added ✓" (done-soft), disabled |
| `adding` | `boolean` | spinner, disabled |
| `onadd(t)` | | the Add button |
| `onopen(t)` | | when set, the name is a button stretched over the card (opens the review) |

## Variants
Grid: md avatar, 2-line clamped description, chips + Add in the footer. List: sm avatar, 1-line description, chips
from `md` up, Add on the right.

## States
Idle · hover (stronger border) · adding · added · no category/routines/connectors (chips omitted) · more than 3
connectors (`+N`).

## Tokens
`bg-surface`, `border-border` → `border-border-strong`, `bg-raised` chips, `text-micro`, `bg-done-soft`/`text-done`.

## Accessibility
`<article>` labelled by its name. Chips are a list labelled "About <name>"; `+N` reads "and N more connectors". The Add
button is labelled "Add <name>" / "<name> added". The focus ring of the stretched name covers the card.
Test ids: `template-card` (`data-template-id`, `data-variant`), `template-open`, `template-add` (`data-state`).

## Open questions
- Real connector icons (catalog icon urls) instead of the plug glyph once Phase 1 wires the catalog.
