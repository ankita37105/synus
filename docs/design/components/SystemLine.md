# SystemLine

`web-panel/src/lib/components/cards/SystemLine.svelte` · kit section `06-WorkCard-SystemLine`

## Problem

In a bot-first chat, things happen that are not messages: the bot messaged another bot, a reply came back,
two bots talked, a routine was created or ran, the context rolled over, someone joined the channel. They need
to be visible in the timeline without competing with the conversation (spec section 3b: "small, centered,
grey", expandable).

## Existing patterns

- `FailedRunsGroup.svelte` folds failed runs into one quiet row — closest in spirit, but chat-specific.
- Steer "Read" status notes and mission/rollover notices in the current chat are ad-hoc text rows.
- Phase 1: SystemLine replaces those ad-hoc rows (steer delivered/read notes, rollover notice, routine notices, bot handoffs). `FailedRunsGroup` stays.

## Props

| Prop | Type | Default | Notes |
|---|---|---|---|
| `kind` | `SystemLineKind` | required | `messaged`, `message_from`, `exchange`, `routine_created`, `routine_ran`, `joined`, `rollover`, `note` |
| `bots` | `{ name; look }[]` | `[]` | inline chips (BotAvatar 14px + name); `exchange` uses one stacked avatar (18px) + "N bots" |
| `text` | `string` | — | routine name (`routine_created`), outcome (`routine_ran`: "quiet"), override (`rollover`), the note (`note`) |
| `count` | `number` | — | **added**: `exchange` only, "2 messages with …" |
| `at` | ISO string | — | full date/time as `title`; short time shown visibly on mobile, on hover/focus at `sm`+ |
| `expandable` | `boolean` | `false` | with `children`: the line becomes a toggle button |
| `open` | `boolean` (bindable) | `false` | **added**: start expanded / control from outside |
| `children` | `Snippet` | — | revealed under the line in a hairline box (e.g. the exchanged messages) |
| `class` | `string` | — | |

Module export: `SYSTEM_ICON: Record<SystemLineKind, IconName>`.

Test ids: `system-line` (root, `data-kind`), `system-line-toggle`, `system-line-more`.

## Variants (copy)

| kind | Renders |
|---|---|
| `messaged` | (arrow-up) Messaged ● Rankem Engineer |
| `message_from` | (chat) Message from ● Analytics Agent |
| `exchange` | (users) 2 messages with ●● 2 bots (one bot: its name) |
| `routine_created` | (clock) Created routine **Overnight PRs** |
| `routine_ran` | (clock) From routine · Overnight PRs |
| `joined` | (plus) Added ● Coder to the channel |
| `rollover` | (layers) Fresh context — earlier chat summarised (or `text`) |
| `note` | free `text` |

## States

- static (div) / expandable collapsed (button, chevron down) / expanded (chevron up, body shown with `rise`).
- hover on the expandable button: `bg-hover`, text to `--muted`.

## Tokens

`text-micro`, `.meta`, `--subtle` (line), `--muted` (names, hover), `--hover`, `--border`, `--r-full`, `--r-card`, `--dur-fast`.

## Accessibility

- Expandable line is a `<button>` with `aria-expanded` and `aria-controls` → the body id.
- Bot names are real text; avatars are `aria-hidden`. For a multi-bot stack the names are in `sr-only` text and the `title`.
- Time is a `<time datetime>`; visible on touch layouts, opacity-revealed on hover/focus on desktop (focus-within, so keyboard users get it).
- Reduced motion: chevron/rise animations collapse via the global rule.

## Open questions

1. Should `messaged` / `message_from` be expandable by default to show the message itself (spec says lines are expandable)?
2. Should consecutive lines of the same kind fold ("3 routine runs · quiet")? That belongs in the timeline, not here.
3. Icons are from the existing `Icon` set (arrow-up, chat, users, clock, plus, layers); a dedicated routine/rollover glyph may read better.
4. `SystemLineKind` has no kind for steer status ("Read") or approvals; `note` covers them for now.
