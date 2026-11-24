# WorkCard

`web-panel/src/lib/components/cards/WorkCard.svelte` · test `WorkCard.test.ts` · kit section `06-WorkCard-SystemLine`

## Problem

Today a "job someone is doing" looks different everywhere: a subagent row, a fleet agent card, a task block,
a findings card, a mission bar. In the bot-first chat they all need to read as the same thing: **who** is doing
**what**, **where**, **how it is going**, and **what you can do about it**. WorkCard is that single visual.

## Existing patterns (read, not changed in Phase 0)

| Today | What it does | Phase 1 |
|---|---|---|
| `SubAgentCard.svelte` | one-line subagent row, Dot + goal + "Working/Done", expandable log | **Replaced** by `WorkCard compact` (+ `onopen` for "Open in agents panel"; the log tail moves into `children`) |
| `agents/AgentCard.svelte` | agent grid card: face, status word, one finding line, quiet stats | **Replaced in chat** by `WorkCard` (bot = the helper, `detail` = the one line, `stats` = steps/tokens/cost). The agents panel grid may keep AgentCard until the panel is redesigned |
| `TaskBlock.svelte` | everything about a task run: live line, helper faces, findings, steps | **Header replaced** by `WorkCard` (title/state/where/elapsed). Its body (steps, helpers list) is passed as `children` and helpers as `WorkCard compact` rows |
| `FindingsCard.svelte` | finished run headline + key points + files + helpers | **Replaced** by `WorkCard` state `done` with the key-point list as `children`; `keyPoints()` stays as a helper |
| `MissionBar.svelte` | mission goal, state, cycle, next wake, Pause/Resume/Stop | **Each cycle** becomes a `WorkCard` (`where: "Mission · cycle 3"`); the bar's controls become `actions`. The goal/next-wake strip is out of scope |
| (new) routine run, delegated PR | — | `WorkCard` with `where: "Routine · …"`, PR `stats: "± 11 files +439 −17"`, actions View PR / Open folder |

## Props

| Prop | Type | Default | Notes |
|---|---|---|---|
| `item` | `WorkItem` (`$lib/bots/types`) | required | `title`, `state`, `where?`, `stats?`, `detail?`, `startedAt?`, `finishedAt?`, `actions?` |
| `bot` | `{ name: string; look: BotLook }` | — | small `BotAvatar` (sm) of who is doing it |
| `compact` | `boolean` | `false` | single row for lists: avatar · title · meta (hidden under `sm`) · pill. No detail, actions or body |
| `progress` | `number` (0..1) | — | 3px bar on the bottom edge, `role="progressbar"`. Clamped. Colour follows state |
| `onaction` | `(value: string) => void` | — | called with `actions[i].value` |
| `onopen` | `() => void` | — | **added (not in brief)**: compact only, turns the row into one button |
| `children` | `Snippet` | — | custom body under the detail (findings list, image strip, step list) |
| `class` | `string` | — | extra classes on the root |

Module exports: `WORK_LABEL: Record<WorkState, string>`, `elapsedText(ms)`.

Test ids: `work-card` (root, with `data-variant="default|compact"` and `data-state`), `work-pill` (`data-state`),
`work-meta`, `work-detail`, `work-more`, `work-actions`, `work-action` (`data-value`), `work-progress`.

## Variants

- **default**: `rounded-card` surface card. Header = avatar · title (1 line ≥ `sm`, 2 lines on mobile) + meta line, pill on the right. Then detail (clamped to 3 lines, "More"/"Less"), `children`, actions row.
- **compact**: transparent hairline row, for helper lists inside a task.
- **progress**: either variant with `progress` set.

## States (pill)

| `state` | Text | Look |
|---|---|---|
| `queued` | Queued | `bg-raised text-subtle`, hollow dot |
| `running` | Running | `running-soft` / `running`, spinning ring |
| `waiting` | Needs you | `waiting-soft` / `waiting`, pulsing dot, card border turns `--st-waiting` |
| `done` | Done | `done-soft` / `done`, ✓ |
| `failed` | Failed | `danger-soft` / `danger`, alert icon |
| `stopped` | Stopped | `bg-raised text-muted`, small square |

Meta line = `where · stats · elapsed`. Elapsed is `finishedAt − startedAt` once finished; while `running` it is
`now − startedAt`, ticking every second from **one shared interval for the whole page** (`createSubscriber`:
starts with the first running card, cleared when the last one unmounts or stops running). Queued/no `startedAt`: no time.

Actions: `primary` = inverse filled pill (`bg-inverse text-on-inverse`), others = outline pill (`border-border-strong`). 32px tall.

## Tokens

`--surface`, `--border`, `--border-strong`, `--raised`, `--inverse`/`--on-inverse`, `--st-*` + `--st-*-soft`,
`--text`/`--text-2`/`--muted`/`--subtle`, `--r-card`, `--r-full`, `.meta` (mono 12px), `text-label`, `text-sm`,
`--dur-slow` for the bar width. No raw colours.

## Accessibility

- Root is an `<article aria-labelledby>` pointing at the title (`<h3>`). Full title in `title` when truncated.
- The pill has `aria-live="polite"` so state changes are announced; status is in words, never colour alone.
- Avatar carries the bot name as `role="img"` label (default variant); decorative in compact (name is in the row's `aria-label` when it is a button).
- "More" is a real button with `aria-expanded` + `aria-controls`; it only appears when the clamp actually cuts text (measured with ResizeObserver; length fallback when the browser cannot measure).
- Progress: `role="progressbar"` with `aria-valuenow` 0–100 and a label.
- Reduced motion: spinner and pulse stop (component CSS plus the global rule in `app.css`).

## Open questions

1. Should the running elapsed tick per second or per minute (TaskBlock uses minutes to stay calm)? Currently seconds.
2. Where do PR branch names go — `where` (used in the kit) or a dedicated `branch` field on `WorkItem`?
3. Should compact rows show the meta on mobile as a second line instead of hiding it?
4. `WorkItem` has no `progress` and no `bot` reference; Phase 1 may want `botId` + `progress` on the type.
5. The 2-line mobile title uses the viewport `sm` breakpoint, not the container width; a container query would make the 375px kit column match a phone exactly.
