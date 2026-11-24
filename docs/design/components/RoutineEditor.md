# Routines: RoutineList, RoutineRow, RoutineEditor, SchedulePicker

Design system v2, Phase 0 (web only, shown on `/dev/kit` section `Routines`). Files live in
`web-panel/src/lib/components/routines/`.

## Problem

A bot needs work that repeats on its own: "check my inbox on weekdays at 9", "watch the site three
times a day". Today Synus only has per-server cron jobs (Scheduled page, `JobForm`), which ask for a
raw cron string, belong to a server instead of a bot, and have no test run, no quiet mode and no
"made by the bot, waiting for you" state. Routines move this into the bot's right panel, in plain
words, with a safe default for routines the bot creates itself (off until you enable them).

## Existing patterns reused

- `ScheduleTime.ts`: `nextRunText()` for the "Next run …" line.
- `agent/Switch.svelte`: the Active switch (`role="switch"`, `aria-checked`).
- `Input`, `Select`, `Button`, `ConfirmModal`, `Icon`, `Dot`, `Spinner`.
- `JobForm.svelte`: same field order (name → when → what), 5000-character instruction cap, cron or
  preset. Routines replace its free-text cron with a picker; "Custom (cron)" keeps the raw option.
- `ScheduleJobList.svelte`: toggle / run now / delete with confirm / past runs. The routine editor is
  the same set of actions, in one panel.

## Components and props

### `RoutineList`
| Prop | Type | Notes |
|---|---|---|
| `routines` | `Routine[]` | rows in given order |
| `selectedId?` | `string \| null` | row with the open editor gets `aria-current` |
| `tz?` | `string` | viewer timezone for the schedule text |
| `onopen?(routine)` | | row click |
| `onadd?()` | | "+" button (hidden when omitted) |
| `legacy?` | `LegacyJob[]` | old per-server cron jobs |
| `onmove?(job)` | | "Move to routine" on a legacy job |
| `id?` | `string` | id prefix (two lists on one page) |

### `RoutineRow`
`routine`, `selected?`, `tz?`, `onclick?(routine)`. Clock in a soft green disc when enabled, grey when
off; name; `schedulesText()`; "Off" chip when disabled; "Made by bot · turn it on to start" when
`createdBy='bot'`, off and never run on schedule; last-run dot (posted = done, failed = error,
quiet/skipped = idle) with screen-reader text.

### `SchedulePicker`
| Prop | Type | Notes |
|---|---|---|
| `schedules` | `RoutineSchedule[]` | read once on mount; remount to reload |
| `onchange?(schedules, valid)` | | after every edit (not on mount) |
| `showErrors?` | `boolean` | show every row's error (after a Save attempt) |
| `tz?` | `string` | default zone for new rows (browser zone when omitted) |
| `disabled?`, `id?` | | |

Presets per row: Every day, Weekdays, Weekly (pick days), Monthly (day N), Every few hours (1, 2, 3,
4, 6, 8, 12; on the hour), Custom (cron, validated). Daily/weekly/monthly rows take one or more
times; times that share a minute become one cron (`15 9,13,17 * * *`), others become extra crons.
Timezone per row. The plain-words result shows live under each row. "Add another" adds a row, ✕
removes one.

### `RoutineEditor`
| Prop | Type | Notes |
|---|---|---|
| `routine` | `EditableRoutine` (`Routine & { quiet?: boolean }`) | |
| `botName?` | `string` | banner text |
| `onsave(routine)` | may return a promise | called with the whole edited routine |
| `ondelete()` | may return a promise | after the confirm modal |
| `ontest()` | may return a promise | rejecting shows "Couldn’t start the test run" |
| `ontoggle?(enabled)` | | Active applies right away; without it Active is part of the draft |
| `onback?()` | | ‹ in the header |
| `saving?`, `error?` | | Save spinner; parent error above the Save bar |
| `validateNow?` | `boolean` | show field errors at once (kit/tests) |
| `tz?`, `historyLimit?` (8) | | |

A new `routine` object from the parent reloads the editor unless the same routine has unsaved edits;
then only `enabled` is taken.

Pure helpers in `schedule.ts` (unit tested in `schedule.test.ts`): `schedulesText`, `draftToSchedules`,
`cronToDraft`, `schedulesToDrafts`, `validateCron`, `draftError`, `daysText`, `formatTime`, `latestRun`,
`awaitingEnable`, `runTime`.

## Variants

- Panel width (`w-panel`, 360px): header fits back, title, Active, Delete (icon), Test run.
- Wide (up to ~720px): same single column, more room for the history.
- Bot-made: banner "Created by <bot> — off until you turn it on" with **Enable**.

## States

- Clean / dirty: the sticky Save/Cancel bar appears only when something changed.
- Saving: Save shows a spinner, Cancel disabled.
- Field errors (on Save): name, instruction (empty or over 5000), no schedule, bad cron / no day /
  no time; the first bad field gets focus.
- Parent error: red text in the bar (`role="alert"`).
- Test run: spinner in the pill, then an inline note (`role="status"`) for 5 s.
- History: empty, outcomes quiet (– subtle), posted (✓ done), failed (✕ danger), skipped (⦸ muted),
  Test / Trigger chips, summary on expand, "Show all N runs".

## Tokens

Surfaces `bg-panel`, `bg-surface`, `bg-raised`, `bg-hover`, `bg-active`; text `fg`, `fg-2`, `muted`,
`subtle`; status `done`/`done-soft`, `danger`/`danger-soft`; `bg-inverse`/`text-on-inverse` for Test
run and selected days; `border-border`, `--input-border`; radii `rounded-card`, `rounded-ctl`,
`rounded-full`; type `text-label`, `text-sm`, `text-meta`, `text-micro`, `.meta`; `z-sticky` for the
Save bar.

## Accessibility

- Every field has a visible label; errors are linked with `aria-describedby` and `aria-invalid`.
- Active is a real switch (`role="switch"`, `aria-checked`, label "Active").
- Day picker buttons use `aria-pressed` and full day names; time inputs are "Time 1", "Time 2"…
- Icon-only buttons have labels (Add routine, Delete routine, Remove schedule N, Back to routines).
- Run rows are buttons with `aria-expanded` when they have a summary; outcome is spoken as text,
  never colour alone. Live schedule text uses `aria-live="polite"`.
- Delete always goes through `ConfirmModal` (dialog, focus handled by `Modal`).

## Legacy server cron jobs

Existing per-server jobs (Scheduled page) are not routines: they belong to a server, not a bot. In
the bot's panel, `RoutineList` shows them under **Server jobs (legacy)** (name, schedule, server) with
**Move to routine**. Moving (Phase 1) should: create a routine on the bot with the job's name, prompt
→ instruction, cron → `schedules[0]` (or a custom row when it is an "every 2h" gap: convert to
`0 */2 * * *` where possible), `enabled` = the job's state, `createdBy='user'`; then pause or delete
the server job after the routine is saved so it never runs twice.

## Open questions

1. Event triggers (email, Slack, GitHub, webhook) are not in the picker yet; `RoutineRun.kind =
   'trigger'` already shows in history. Add a "When something happens" row type later.
2. `quiet` is a local extension (`EditableRoutine`); add it to the shared `Routine` type in Phase 1.
3. Minute for "Every few hours" is fixed at :00; is an offset needed?
4. Should run history page from the hub instead of `routine.runs`?
5. Hub cron dialect: we emit plain 5-field crons with numeric weekdays (0–6); confirm the runner's
   timezone handling per schedule.
