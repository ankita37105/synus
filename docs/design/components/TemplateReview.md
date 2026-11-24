# TemplateReview

File: `web-panel/src/lib/components/templates/TemplateReview.svelte` · kit: `/dev/kit#Templates`

## Problem
Adding a template hands someone else's instructions to a bot that can act for you. The review must show exactly what
comes in, make clear it is someone else's text, and show what needs connecting and what will run.

## Existing patterns
`Modal` (dialog, focus trap, bottom sheet on phones), collapsible rows, `Badge` ok/warn, `.meta`.

## Props
| Prop | Type | Notes |
|---|---|---|
| `template` | `TemplateDetail` | local type in `templates.ts`: `BotTemplate` + `instructions`, `memories[]`, `routineList[]` ({name, schedule}), `connections[]` ({name, connected}), `updatedAt?` |
| `open` | `boolean` (bindable) | |
| `adding` | `boolean` | spinner on "Add bot" |
| `onadd(t)`, `onconnect?(name)`, `onclose?()` | | |

## Variants
None.

## States
Sections collapsed/expanded (instructions open by default) · all connected / some to connect / none · no routines ·
adding.

## Tokens
`bg-panel` modal, `bg-waiting-soft` untrusted note, `bg-bg` instruction block, `font-mono text-xs`.

## Accessibility
Modal dialog semantics. Section toggles are buttons with `aria-expanded`/`aria-controls`. Instructions are plain text
in a `<pre>` (never markdown or HTML) under the note "Read this before adding — templates can contain instructions."
Routines carry an "Off" badge (not colour alone).
Test ids: `template-review` (`data-template-id`), `template-review-toggle` (`data-section=context|connections|routines`),
`template-review-untrusted`, `template-review-instructions`, `template-review-add`.

## Open questions
- Disable "Add bot" until the instructions section has been opened?
- Where does a row's "Connect" go? (Phase 1: the connectors flow.)
