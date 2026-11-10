# Nexus Design System — Foundation

Dark-first, Telegram-style, lightweight. Single token source drives both the SvelteKit web
panel (CSS vars + Tailwind) and informs the Android Compose theme.

## Design Tokens

### Color — semantic (dark default)
| Token | Value | Use |
| --- | --- | --- |
| `--bg` | `#0e1621` | app background |
| `--bg-elev` | `#17212b` | panels, sidebar |
| `--bg-input` | `#242f3d` | inputs, bubbles (incoming) |
| `--accent` | `#2ea6ff` | primary actions, links, outgoing bubble |
| `--accent-hover` | `#54b6ff` | hover |
| `--text` | `#ffffff` | primary text |
| `--text-dim` | `#8698a8` | secondary text, timestamps |
| `--border` | `#101921` | separators |
| `--ok` | `#4dcb5f` | success |
| `--warn` | `#e8b23a` | warning |
| `--err` | `# e5484d` | error/destructive |

Light theme overrides the same vars under `[data-theme="light"]` (ship later).

### Typography
System stack: `-apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif`.
Scale (1.25 ratio): `--fs-xs 12 / --fs-sm 14 / --fs-md 16 / --fs-lg 20 / --fs-xl 25 / --fs-2xl 31`.
Weights: 400 / 500 / 600. Line-heights: tight 1.2, normal 1.5.

### Spacing (4px base)
`--sp-1 4 · --sp-2 8 · --sp-3 12 · --sp-4 16 · --sp-5 24 · --sp-6 32 · --sp-8 48`.

### Radius / elevation / motion
Radius: `--r-sm 6 · --r-md 10 · --r-lg 16 · --r-full 9999`.
Shadow: `--sh-1 0 1 2 rgba(0,0,0,.3) · --sh-2 0 4 12 rgba(0,0,0,.4)`.
Motion: `--d-fast 120ms · --d-base 200ms`, easing `cubic-bezier(.2,.8,.2,1)`.

## Core Components (variants · states)

| Component | Variants | States |
| --- | --- | --- |
| Button | primary, secondary, ghost, danger | default, hover, active, disabled, loading |
| Input / Textarea | default, error | default, focus, disabled, error |
| MessageBubble | incoming, outgoing, system | sending, sent, failed |
| Avatar | sm, md, lg | — |
| ThreadListItem | — | default, active, unread |
| Toast | info, ok, warn, err | enter, visible, exit |
| Modal | — | open, closing |
| SubAgentCard | — | running, done, error (collapsible) |
| Badge | credit, model, status | — |
| Spinner | sm, md | — |

Accessibility baseline: all interactive elements keyboard-reachable, visible `:focus-visible`
ring (`--accent`), ARIA roles on Modal (`dialog`), Toast (`status`), live regions for streaming
message deltas. Min touch target 44px on Android/overlay.
