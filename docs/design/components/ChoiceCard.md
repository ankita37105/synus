# ChoiceCard

Status: Phase 0 (design system v2), built and shown on `/dev/kit` (section `ChoiceCard`). Not used by any screen yet.

File: `web-panel/src/lib/components/cards/ChoiceCard.svelte` · test: `ChoiceCard.test.ts` beside it · kit: `web-panel/src/routes/dev/kit/sections/05-ChoiceCard.svelte`.

## Problem

A bot regularly needs one decision from the user: "Want me to send that to Lilet?", "Approve these write actions?", "Run this command?", "Which repo?". Today that is `ApprovalCard`: an eyebrow, a summary, a consequence badge, the command, and a row of pill buttons (approvals) or chips plus a textarea (clarify). It works, but:

- the buttons wrap unpredictably and are hard to scan on phones;
- there is no keyboard shortcut for answering;
- the approval and clarify layouts look different although they are the same thing: a question with a few answers;
- it is wired straight to the hub (`api.respond`, `live.markApproval`), so it cannot be reused for bot questions, routine prompts or channel decisions.

ChoiceCard is one presentational card for all of them: a title, lettered option rows (A / B / C), an optional typed answer, and a quiet one-line result after the pick (reference: docs/specs/GROK-BOT-REFERENCE.md, section 3b, choice cards).

## Existing patterns

- `ApprovalCard.svelte` (kept as is in Phase 0). Modes: approval (once / session / always / deny, consequence badge from `consequenceOf()`), privileged root-helper action (once / deny, details list), connector side effect (action line + argument rows), clarify (option chips + free text), clarify with a vault login form (`LoginRequestCard`). After a decision it shrinks to a single line with a check or a cross.
- `Badge` for the consequence (tones `ok`, `warn`, `err`; ApprovalCard's `neutral` maps to no badge or `ok`, see below).
- The folded command block (two-line clamp, "Show all") is reused for `detail`, now clamped at three lines.

## Props

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `title` | `string` | required | The question. `text-label`. Also the card's accessible name. |
| `subtitle` | `string?` | | Muted line under the title, e.g. "I won't send anything until you pick." |
| `options` | `ChoiceOption[]` | required | From `$lib/bots/types`. `value`, `label`, `hint?` (right side), `tone?: 'default' \| 'danger'`. The first 26 get letters A–Z. |
| `picked` | `string?` | bindable | Chosen value. Equals `textValue` for a typed answer. |
| `pickedText` | `string?` | bindable | The typed answer when the free-text row was used. |
| `onpick` | `(value, text?) => void \| Promise<void>` | required | Return a promise to get the `pending` state; a rejection gives `error` (its `message` is shown). |
| `allowText` | `boolean` | `false` | Adds the "Something else…" input with a send button. |
| `textPlaceholder` | `string` | `'Something else…'` | |
| `textValue` | `string` | `'text'` | The `value` passed to `onpick` for a typed answer. |
| `badge` | `{ tone: 'ok' \| 'warn' \| 'err'; label }?` | | Consequence badge, top right. Exported type `ChoiceBadge`. |
| `detail` | `string?` | | Monospace preview (command, email body, list of writes). Folded to 3 lines when long, "Show all" toggle. |
| `detailLabel` | `string` | `'Details'` | Accessible name of the detail block ("Command", "Email body"). |
| `dismissible` | `boolean` | `false` | Shows the ✕ button top right; Escape also dismisses. |
| `ondismiss` | `() => void?` | | |
| `state` | `'open' \| 'pending' \| 'done' \| 'expired' \| 'error'` | `'open'`, bindable | The card drives it itself from `onpick`; a parent may set it (e.g. `expired` when the hub closes the question, `done` for history). Exported type `ChoiceCardState`. |
| `error` | `string?` | | Message for the `error` state (overrides the rejection message). |
| `undoable` | `boolean \| number` | `false` | After a pick, shows "Undo Ns" for 5 s (`true`) or N seconds. |
| `onundo` | `() => void?` | | Called on undo; the card goes back to `open` and clears `picked`. |
| `compact` | `boolean` | `false` | Phones and narrow panes: tighter padding, hints under the label. |

Module exports: `letterOf(i)`, `ChoiceCardState`, `ChoiceBadge`.

Test ids: `choice-card` (root; `data-state`, `data-picked`), `choice-option` (each row; `data-value`, `data-tone`), `choice-picked` (collapsed row), `choice-expired`, `choice-undo`, `choice-dismiss`, `choice-badge` (`data-tone`), `choice-detail`, `choice-detail-toggle`, `choice-text-form`, `choice-text`, `choice-text-send`, `choice-error`, `choice-retry`, `choice-live`.

## Variants

- **Question** (title + subtitle + A/B/C), optionally dismissible.
- **Approval** (badge + detail + options, a `danger` option for Deny).
- **Clarify** (options + `allowText`), or text only with `options={[]}`.
- **Compact** for the 375px layout.

### Mapping ApprovalCard modes to ChoiceCard (Phase 1 swap)

The hub wiring moves to a thin wrapper (e.g. `ApprovalChoice.svelte`) that builds props from an `ApprovalRow` and calls `api.respond` + `live.markApproval` inside `onpick`.

| ApprovalCard mode | ChoiceCard props |
| --- | --- |
| Approval, command | `title` = `approval.summary` (or "Run a command"); `detail` = `approval.command`, `detailLabel="Command"`; `badge` = `consequenceOf(command)` with tone `neutral` → `ok` (or omit); `options` from `approval.choices` in order once/session/always/deny: `Allow once`, `Allow for this chat` (session), `Always allow`, `Deny` with `tone: 'danger'`; `onpick(v)` → `api.respond({ decision: v === 'deny' ? 'deny' : 'approve', choice: v })`. |
| Connector side effect (`gmail_send` …) | `title` = `connectorToolInfo(tool).action`; `subtitle` = connector name + summary; `detail` = `approvalRows(tool, args)` joined as `Label: value` lines (email body last), `detailLabel` = "What will be sent"; `badge` `{ warn, 'Acts for you' }`; same options. |
| Privileged root-helper action | `title` "System change: " + verb; `detail` = the privRows lines plus `priv.detail`; `badge` `{ warn, 'Changes the system' }`; options only `once` and `deny`. |
| Scheduled source / child-task asker | Put into `subtitle`: "From a scheduled job", "vps-3 asks". |
| Clarify | `title` = `approval.summary`; `options` = `approval.options.map(o => ({ value: o, label: o }))`; `allowText`; `onpick(v, text)` → `api.respond({ decision: 'answer', text: text ?? v })`. |
| Clarify with vault login | Not a choice: keep `LoginRequestCard` (Phase 1 may render it under a ChoiceCard header with `options={[]}`). |
| Settled (approved / denied / answered) | `state="done"`, `picked` = the stored `answer` (`pickedText` for a typed one). Denied shows the danger-toned label. |
| Closed by the hub without an answer | `state="expired"`. |
| `toast.err` on failure | Replaced by `state="error"` inline with Try again. |
| `compact` | `compact`. |

## States

| State | Look |
| --- | --- |
| `open` | Full card, rows hover to `--hover`, letter chip brightens. |
| `pending` | Rows disabled and dimmed; the chosen row gets `--active`, an inverted letter chip and a spinner; `aria-busy`. Dismiss disabled. |
| `done` | One compact row: done-coloured ✓, small done-tinted letter chip, label (or “typed answer”), the title in subtle text (hidden when compact), "Undo Ns" while the window lasts. |
| `expired` | One greyed row: clock icon, title, "No longer needed". Keys do nothing. |
| `error` | Full card stays open with an inline danger-soft strip: message + "Try again" (re-sends the same pick). Rows stay usable to pick something else. |

## Tokens

`bg-surface`, `border-border`, `rounded-card` (card); `rounded-ctl`, `bg-hover`, `bg-active` (rows); letter chip `--raised`, `--border-strong`, `--muted`, `--font-mono`, `--fs-micro`, `--r-sm`, picked chip `--inverse`/`--on-inverse`; danger `--st-error`, `--st-error-soft`; done `--st-done`, `--st-done-soft`; detail `bg-bg`, `font-mono text-meta text-fg-2`; text input `--input-border`, `--input-border-hover`, focus `--accent`; send button `bg-inverse`. Motion: `.rise` on mount, `.pressable`, `--dur-fast` + `--ease`. No raw colours.

## Accessibility

- Root is `role="group"` labelled by the title (described by the subtitle), focusable (`tabindex=-1`) and lists its shortcuts in `aria-keyshortcuts`.
- Options are a `<ul aria-label="Choices">` of real `<button>`s. The visible name is the label (plus hint); the letter chip is `aria-hidden` and the button carries `aria-keyshortcuts="A"`.
- Letter keys A–Z pick while focus is anywhere inside the card, except in the text input; modifier keys are ignored. Escape dismisses when `dismissible`.
- Focus stays on the card after the rows collapse or change (pick, error), and goes back to the first row on Undo.
- A polite live region announces "Sending B: Hold off…", "Chose B: Hold off", errors, and "Choice undone".
- Rows are at least 44px tall. Focus ring is the global `--ring` outline. Danger is never colour only: the label says Deny.
- Spinner has `role="status"`.

## Open questions

1. Should letters be stable per option value across re-renders when the hub reorders choices? (Now: by index.)
2. Is "Allow for this chat" the right label for the hub's `session` choice everywhere, or only in bot chats?
3. Undo after an approval that already ran a command cannot really undo: Phase 1 should only pass `undoable` for picks the hub can still cancel (e.g. a send scheduled with a delay).
4. Should `expired` keep the options visible (greyed) for context instead of one row?
5. Typed answer with no options at all: should the input autofocus when the card appears? (Not now: avoids stealing focus from the composer.)
6. ApprovalCard's `neutral` consequence tone has no `ChoiceBadge` equivalent; add `neutral` to `badge.tone` or drop the badge for low-risk commands?
