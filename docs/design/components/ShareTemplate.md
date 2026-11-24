# ShareTemplate

File: `web-panel/src/lib/components/templates/ShareTemplate.svelte` · kit: `/dev/kit#Templates`

## Problem
After "Share as template" the user needs to see what is shared and what is not, then make, copy or stop a link.

## Existing patterns
Chat cards (`ApprovalCard`), `Badge`, small `Button`s.

## Props
`name`, `look: BotLook`, `status: 'draft' | 'shared'`, `link?`, `memories: number`, `connectors: number`, `busy?`,
`onview()`, `oncreatelink()`, `oncopy(link)` (after the clipboard write), `onstop()`.

## Variants
None (max-w-md card; fits the chat column and the panel).

## States
Draft: "Draft" chip, "Create link" · creating (busy) · Shared: "Shared" chip, read-only link field, "Copy link" →
"Copied" for 2s, "Stop sharing" (danger, busy while stopping). `status=shared` without a link renders as draft.

## Tokens
`bg-surface` card, `bg-done-soft` shared chip, input outline tokens for the link field.

## Accessibility
Section labelled by its title; the link field has a hidden label and selects on focus (the fallback when the
clipboard is blocked); "Link copied" is announced in a polite live region.
Test ids: `share-template` (`data-status`), `share-template-summary`, `share-template-link`.
The summary comes from `shareSummary()` in `templates.ts` (unit-tested).

## Open questions
- Team vs public link: only one kind of link for now.
- Stop sharing has no confirm; the parent can wrap it in `ConfirmModal`.
