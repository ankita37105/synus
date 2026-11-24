# FolderHeader

`web-panel/src/lib/components/bots/FolderHeader.svelte` (design system v2, Phase 0)

## Problem

Bots are grouped into folders ("Ops", "Engineering", "Unassigned", "Hidden bots"). Each group needs a quiet header that
collapses the group, shows how many items are in it, and offers a "+" without adding noise to the sidebar.

## Existing patterns

- `.meta` / `text-meta` labels: sentence case, no uppercase eyebrows (DESIGN-SYSTEM.md).
- The hover-reveal delete button in `ThreadListItem` (`opacity-0 group-hover:opacity-100`, always visible on touch).
- `Icon` `chevron-down`, `plus`.

## Props

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `name` | `string` | required | shown as written (sentence case), truncates |
| `count` | `number` | – | hidden when it is undefined |
| `collapsed` | `boolean` | required | controlled |
| `ontoggle` | `() => void` | required | |
| `onadd` | `() => void` | – | shows the "+" button |
| `addLabel` | `string` | `Add to <name>` | accessible name for "+" |
| `controls` | `string` | – | id of the list, for `aria-controls` |
| `class` | `string` | `''` | |

## Variants

With or without a count. With or without the "+".

## States

Expanded (the chevron points down), collapsed (the chevron is rotated -90°), and hover (the name goes `text-fg` and "+" appears).
When focus is inside the header, "+" also shows.

## Tokens used

`text-meta`, `text-muted`, `text-subtle`, `text-fg`, `bg-hover`, `rounded-ctl`, `rounded-full`, `duration-fast`.

## Accessibility

- A native `<button>` with `aria-expanded`, so Enter and Space toggle it. ArrowRight opens and ArrowLeft closes it (tree-like).
- The count is read as ", 4 items".
- On touch devices (`pointer: coarse`) the header is 44px tall and "+" is 44px, and "+" is always visible (`hover: none`).
- The chevron rotation is turned off under `motion-reduce`.

## data-testid

`folder-header` (root, `data-collapsed`), `folder-toggle`, `folder-add`.

## Open questions

- Rename, delete and reorder for folders (a context menu or "…"). Phase 1.
- Should a collapsed folder show an aggregate unread count?
