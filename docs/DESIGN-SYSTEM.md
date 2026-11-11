# Synus design system (summary)

Status: current as of 2026-11-11.

Source of truth: `web-panel/src/lib/styles/tokens.css`. Do not copy values from this page into code. Read the tokens file.

The style is calm and monochrome: near-black by default, a light mode, one accent colour, hairline borders instead of shadows, and small, quiet motion. Patterns are inspired by current AI chat apps. The look is our own.

## How to use the tokens

- **CSS variables:** `var(--bg)`, `var(--text)`, and so on. Works everywhere.
- **Tailwind:** `web-panel/tailwind.config.js` maps the same variables to utility names. Examples: `bg-bg`, `bg-sidebar`, `bg-surface`, `bg-raised`, `bg-hover`, `border-border`, `border-border-strong`, `text-fg`, `text-muted`, `text-subtle`, `bg-accent`, `text-on-accent`, `bg-inverse`, `text-on-inverse`, `bg-accent-soft`, `text-running`, `text-waiting`, `text-done`, `text-danger`.
- **Theme switch:** set `data-theme="dark"` (default) or `data-theme="light"` on `<html>`. No per-component variants are needed.

Do not hard-code colours, radii or font sizes in components.

## Colour

Dark is the default. Light is the same names with different values.

| Token | Dark | Light | Use |
| --- | --- | --- | --- |
| `--bg` | `#0a0a0a` | `#ffffff` | Page background |
| `--sidebar` | `#111111` | `#f7f7f8` | Sidebar |
| `--surface` | `#171717` | `#f4f4f5` | Cards, composer |
| `--raised` | `#212121` | `#ececee` | Menus, raised panels |
| `--hover` | `#262626` | `#e7e7ea` | Hover state |
| `--border` | white 8% | black 8% | Hairline dividers |
| `--border-strong` | white 16% | black 16% | Inputs, stronger edges |
| `--text` | `#fafafa` | `#0d0d0d` | Main text |
| `--muted` | `#a1a1a1` | `#636363` | Secondary text |
| `--subtle` | `#6b6b6b` | `#8d8d8d` | Hints, timestamps |
| `--accent` | `#2f7bff` | `#2f7bff` (inherited) | Primary action, links, focus |
| `--accent-soft` | accent 14% | accent 10% | Selected backgrounds |
| `--on-accent` | `#ffffff` | `#ffffff` (inherited) | Text on accent |
| `--inverse` | `#fafafa` | `#0d0d0d` | Primary button fill |
| `--on-inverse` | `#0a0a0a` | `#fafafa` | Text on primary button |
| `--overlay` | black 60% | black 35% | Modal backdrop |
| `--pop-shadow` | strong | soft | Menus and modals only |

Status colours are the same in both themes:

| Token | Value | Meaning |
| --- | --- | --- |
| `--st-running` | `#3b82f6` | Task running |
| `--st-waiting` | `#f59e0b` | Waiting for you (approval) |
| `--st-done` | `#22c55e` | Done |
| `--st-error` | `#ef4444` | Failed or error |

Rules:

- One accent colour only. It is for actions and focus, not decoration.
- Use the status colours only for status.

## Shape and layout

| Token | Value | Use |
| --- | --- | --- |
| `--r-sm` | 6px | Small controls |
| `--r-md` | 10px | Default |
| `--r-lg` | 16px | Cards |
| `--r-xl` | 24px | Composer |
| `--r-full` | 9999px | Pill and round buttons |
| `--sidebar-w` | 260px | Sidebar width. Becomes a drawer under 768px. |
| `--col-w` | 768px | Maximum width of the chat column |

Spacing: `tokens.css` does not define spacing tokens yet. Use multiples of 4px.

## Type

- Font: Geist Variable, with system fallbacks. Code uses Geist Mono. Both come from the `@fontsource` packages, so nothing loads from a third-party CDN.
- Scale (Tailwind names): `xs` 12px, `sm` 13px, `label` 14px at weight 500, `base` 15px with line height 1.6, `title` 20px at weight 600, `display` between 34px and 56px at weight 600.
- Letter spacing: `tight` (-0.01em) for body text.

## Motion

- Duration: 160ms (`--dur`). Easing: `cubic-bezier(0.2, 0, 0, 1)` (`--ease`).
- Use short fades and slides only.
- A calm shimmer on "Thinking…" is allowed. It becomes "Thought for Ns" when done.
- Respect the user's reduced-motion setting. Turn off shimmer and slides when it is on.

## Components

Components live in `web-panel/src/lib/components/`.

| Group | Components |
| --- | --- |
| Basics | `Button`, `Input`, `Textarea`, `Select`, `Segmented`, `Badge`, `Avatar`, `AgentAvatar`, `Dot`, `Spinner`, `Icon` |
| Overlays | `Modal`, `ConfirmModal`, `Menu`, `Toast` |
| Chat | `Composer`, `MessageBubble`, `Markdown`, `TaskBlock`, `SubAgentCard`, `ApprovalCard`, `ThreadListItem` |
| Layout | `Sidebar`, `PageHeader`, `EmptyState` |
| Servers and secrets | `ServerCard`, `ServerConnect`, `AddServerModal`, `NodePicker`, `SecretList`, `SecretRow`, `SecretValueModal`, `EnvForm`, `ModelKeyForm`, `SealNote`, `NeedServerNotice`, `AgentIdentityForm` |

Design rules for them:

- **Agent replies are plain text.** They are not chat bubbles. Use a quiet action row under each reply.
- **Steps are collapsible.** Each step is one line. Expand it to see the tool call and elapsed time.
- **Borders over shadows.** Use hairline borders. Save shadows for menus and modals.
- **Agent identity.** The user names their agent and picks an avatar shape (`orb`, `square`, `blob` or `spark`) and a colour. The avatar shows in the sidebar and in chat.

## Accessibility baseline

- Every interactive element is reachable by keyboard.
- A visible focus ring uses `--accent`.
- Modals have `role="dialog"`. Toasts use `role="status"`.
- Streaming text should sit in a live region, so screen readers hear new text. This is a rule for new work.
- Touch targets are at least 44px on touch devices.
