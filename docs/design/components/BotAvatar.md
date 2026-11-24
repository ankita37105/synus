# BotAvatar

Component: `web-panel/src/lib/components/bots/BotAvatar.svelte`
Helpers: `web-panel/src/lib/bots/look.ts` · Kit: `/dev/kit#BotAvatar`

## Problem

The bot-first shell shows many bots side by side (sidebar rows, rail, tiles, chat headers, channels). Each bot needs a calm, recognisable identity that works at 24px, follows the theme, can carry a status and an unread mark, and can stand for a group (channel). The old `AgentAvatar` takes a raw hex colour, has only four shapes, ignores the theme and hard-codes white/black gradient stops.

## Existing patterns

- `AgentAvatar.svelte`: orb, square, blob, spark in a 40×40 viewBox with a soft radial highlight. Now a thin wrapper: maps `{shape, color: '#hex'}` to a `BotLook` with `lookFromAvatar()` and renders `BotAvatar`. Call sites are unchanged.
- `agents/AgentFace.svelte`: initials avatar for helpers with a state ring. Kept as initials; its tint now comes from the `--av-N` palette (`colorFromId(id)`) instead of hand-tuned HSL, and the badge glyph uses `text-bg` (the old `text-white` was a no-op because the palette has no white).
- `Dot.svelte`: status dot; BotAvatar's corner dot uses the same status tokens and pulse keyframes (`pulse-dot` in `app.css`).

## Props

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `look` | `BotLook` (`{ shape: BotShape; color: BotColor }`) | required | Shape and palette index 1..10. |
| `size` | `'sm' \| 'md' \| 'lg' \| number` | `'md'` | sm/md/lg = `--avatar-sm/md/lg` (24/40/64). A number is px. |
| `status` | `BotStatus` | `'idle'` | Corner dot bottom-right. `idle` shows nothing. |
| `unread` | `boolean` | `false` | Accent dot top-right. |
| `stack` | `BotLook[]` | none | Channel mode when it has 2+ entries (1 entry renders that look). |
| `label` | `string` | none | Accessible name. Absent: the avatar is `aria-hidden`. |
| `class` | `string` | `''` | Extra classes on the root `<span>`. |

CSS hook: `--av-cut` (default `var(--bg)`) is the colour of the ring around dots and stacked members. Set it on a parent when the avatar sits on a surface, e.g. `style="--av-cut: var(--surface)"`.

## Variants

- **Shapes (8):** `orb`, `square`, `blob`, `spark` (legacy), and `diamond` (rounded rhombus), `hex` (rounded pointy-top hexagon), `petal` (leaf: two opposite corners fully round, two nearly square), `ring` (annulus). No faces or eyes.
- **Colours (10):** `--av-1..10`: ember, coral, amber, moss, teal, sky, iris, rose, sand, stone (`COLORS` in `look.ts`). Light theme uses darker fills from the tokens automatically.
- **Sizes:** sm 24, md 40, lg 64, or any px number (legacy callers use 12-64).
- **Stack:** 2 members: two overlapping discs on a diagonal (66% of the box each). 3 members: a triangle (56%). More than 3: the first two members plus a `+N` disc (N = members not shown), so the count is always honest.

## States

| State | Visual |
| --- | --- |
| idle | no dot |
| running | `--st-running` dot, slow opacity pulse (off under reduced motion) |
| waiting | `--st-waiting` dot |
| error | `--st-error` dot |
| offline | hollow ring: `--subtle` outline, page-coloured centre |
| unread | `--accent` dot top-right (combines with any status) |

Dot size: `clamp(6px, 28% of the avatar, 16px)`, with a page-coloured cut ring.

## Tokens used

`--av-1..--av-10`, `--avatar-sm/md/lg`, `--st-running`, `--st-waiting`, `--st-error`, `--subtle`, `--accent`, `--raised`, `--text-2` (`text-fg-2`), `--bg` (via `--av-cut`), `--ease`. Gradient highlight/shade stops use local custom props `--av-hl` / `--av-sh` (white/black at 42% / 22% opacity, same as the old avatar); no hex values in the component. `look.ts` keeps reference hex values only to map legacy colours, never to paint.

## Accessibility

- With `label`: root is `role="img"` with `aria-label` = label plus status words and unread, e.g. "Atlas, working, unread" (running = working, waiting = needs you, error = has a problem, offline = offline). Without `label`: `aria-hidden="true"`, so put it next to visible text that says the name and status.
- Never colour alone: rows using the dot must also show the status in words or an icon.
- Not interactive on its own; when wrapped in a button/link, the wrapper owns focus and the 44px touch target.
- Running pulse is CSS and is disabled under `prefers-reduced-motion: reduce`.
- Gradient ids are unique per instance (`$props.id()`), so many avatars on one page do not clash and SSR/hydration ids match.
- Palette fills keep 3:1 against `--bg` in both themes (see tokens).

## Open questions

- Should channel stacks show a status at all, or only unread? (Currently both are allowed.)
- The `+N` disc at `sm` is 13px with 7px text: readable only as a hint. Consider hiding it at `sm` and relying on the label.
- `nearestColor` maps the old 8 picker colours: blue to sky, violet to iris, pink to rose, orange to ember, yellow to amber, green to moss, teal to teal, grey to stone. `AgentIdentityForm` still offers hex swatches; Phase 1 should switch it to the 10-colour palette and 8 shapes and store `BotLook`.
- Light-theme highlight strength is the same as dark; tune `--av-hl` opacity if fills look chalky.
