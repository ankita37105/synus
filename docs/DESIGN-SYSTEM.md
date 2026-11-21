# Synus design system (summary)

Status: current as of 2026-11-21 (warm dark refresh).

Source of truth: `web-panel/src/lib/styles/tokens.css`. Do not copy values from this page into code. Read the tokens file.

The style is calm and warm: a warm near-black by default, a warm off-white light mode, one orange accent used sparingly, hairline borders instead of shadows, and small, quiet motion. Content leads; chrome stays out of the way. The look is our own.

## How to use the tokens

- **CSS variables:** `var(--bg)`, `var(--text)`, and so on. Works everywhere.
- **Tailwind:** `web-panel/tailwind.config.js` maps the same variables to utility names, for example `bg-bg`, `bg-sidebar`, `bg-surface`, `bg-raised`, `bg-panel`, `bg-hover`, `bg-active`, `border-border`, `border-border-strong`, `text-fg`, `text-fg-2`, `text-muted`, `text-subtle`, `bg-accent`, `hover:bg-accent-hover`, `text-on-accent`, `bg-accent-soft`, `ring-ring`, `bg-inverse`, `text-on-inverse`, `text-running|waiting|done|danger`, `bg-running-soft|waiting-soft|done-soft|danger-soft`.
- **Theme switch:** set `data-theme="dark"` (default) or `data-theme="light"` on `<html>`. No per-component variants are needed.
- **Names are stable.** Change values, add new names, never rename or remove one: many components use them.

Do not hard-code colours, radii or font sizes in components.

## Colour

| Token | Dark | Light | Use |
| --- | --- | --- | --- |
| `--bg` | `#131211` | `#f9f8f7` | Page background |
| `--sidebar` | `#171614` | `#f3f2f0` | Sidebar |
| `--panel` | `#1a1917` | `#ffffff` | Modals and sheets |
| `--surface` | `#201f1d` | `#f0eeed` | Cards, composer |
| `--raised` | `#2b2927` | `#eae8e6` | Menus, chips, raised panels |
| `--hover` | `#23211f` | `#ebe9e7` | Hover state |
| `--active` | `#2f2d2a` | `#e2e0dd` | Pressed or selected row |
| `--border` | white 7.5% | ink 8% | Hairline dividers |
| `--border-strong` | white 14% | ink 15% | Stronger edges, secondary buttons |
| `--input-border` | `#6e6b67` | `#8c8782` | Form control outlines (3:1 on the page) |
| `--text` | `#ffffff` | `#191817` | Main text |
| `--text-2` | `#d4d4d4` | `#3d3a37` | Body copy under a heading |
| `--muted` | `#a3a3a3` | `#5f5b57` | Secondary text |
| `--subtle` | `#8e8b87` | `#6d6964` | Hints, timestamps, mono labels |
| `--accent` | `#fa7500` | `#b34d00` | The main action, links, focus |
| `--accent-hover` | `#ff8a24` | `#9c4300` | Hover on accent fills |
| `--accent-soft` | orange 14% | orange 12% | Selected backgrounds, input focus halo |
| `--on-accent` | `#131211` | `#ffffff` | Text on accent (dark text on bright orange keeps contrast) |
| `--ring` | orange 70% | orange 65% | Keyboard focus ring |
| `--inverse` | `#f5f4f2` | `#191817` | Primary button fill |
| `--on-inverse` | `#131211` | `#f9f8f7` | Text on primary button |
| `--overlay` | warm black 66% | ink 32% | Modal backdrop |
| `--pop-shadow` | strong | soft | Menus and modals only |
| `--island-shadow` | soft | very soft | Floating islands (composer) |

Status colours are muted, with a soft fill for chips:

| Token | Dark | Light | Meaning |
| --- | --- | --- | --- |
| `--st-running` | `#7ea6f2` | `#3563c9` | Working |
| `--st-waiting` | `#e3a643` | `#a15c07` | Waiting for you |
| `--st-done` | `#5cb87f` | `#2f7d4a` | Done |
| `--st-error` | `#e8706a` | `#c2362b` | Failed |
| `--st-*-soft` | 13% | 10% | Chip and halo fills |

Rules:

- One accent, used sparingly: the single main action on a screen, focus, the odd highlight. Most buttons are quiet (`secondary`, `ghost`). The white `primary` button is the usual call to action.
- Status colours are only for status. Never colour alone: pair with a word or icon.

## Shape and layout

| Token | Tailwind | Value | Use |
| --- | --- | --- | --- |
| `--r-sm` | `rounded-sm` | 6px | Tiny controls, focus outline |
| `--r-ctl` | `rounded-ctl` | 8px | Inputs, selects, textareas |
| `--r-md` | `rounded` / `rounded-md` | 10px | Default |
| `--r-card` | `rounded-card` | 12px | Cards, menus |
| `--r-lg` | `rounded-lg` | 16px | Large cards |
| `--r-island` | `rounded-island` | 22px | Floating islands: composer, modals |
| `--r-xl` | `rounded-xl` | 22px | Old name, same as island |
| `--r-full` | `rounded-full` | pill | Buttons, chips, badges |
| `--sidebar-w` | `w-sidebar` | 260px | Sidebar. Becomes a drawer under 768px. |
| `--col-w` | `max-w-col` | 768px | Chat column |

Spacing: multiples of 4px.

Helper classes in `app.css`:

- `.island`: surface fill, hairline, 22px radius, soft lift. For the composer and floating panels.
- `.chip`: 30px pill for filters, tags and quick actions. Set `aria-pressed="true"` (or `aria-selected`) for the on state.

## Type

- Font: Geist Variable for text, Geist Mono Variable for code and metadata. Both are bundled (`@fontsource-variable`), nothing loads from a CDN.
- Weights: body 425 (`font-normal`), medium 525 (`font-medium`), strong 650 (`font-semibold`, headings, `<strong>`). Tokens: `--fw-body`, `--fw-medium`, `--fw-strong`.
- Scale: `meta` 12px, `xs` 12px, `sm` 13px, `label` 14px/525, `base` 15px/1.6 (body), `title` 20px/650, `display` 34-56px/650.
- **Metadata labels** (`.meta`, and the old name `.eyebrow`): Geist Mono 12px, sentence case, `--subtle` colour, tabular numbers. Use for timestamps, counts, section labels, model names. No more uppercase eyebrows.
- Letter spacing: -0.01em for body, -0.02em for headings.

## Motion

- Easing: `cubic-bezier(0.2, 0, 0, 1)` (`--ease`, Tailwind `ease-out`).
- Durations: `--dur-fast` 120ms (hover, press; Tailwind `duration-fast`), `--dur` 160ms (default), `--dur-slow` 240ms (enter, `.rise`), `--dur-slower` 320ms (large panels).
- Short fades and small slides only. Press feedback is a 0.98 scale.
- A calm shimmer on "Thinking…" is allowed.
- Reduced motion: all animations and transitions collapse to instant, shimmer and press scale turn off.

## Components

Components live in `web-panel/src/lib/components/`.

| Group | Components |
| --- | --- |
| Basics | `Button`, `Input`, `Textarea`, `Select`, `Segmented`, `Badge`, `Avatar`, `AgentAvatar`, `Dot`, `Spinner`, `Icon` |
| Overlays | `Modal`, `ConfirmModal`, `Menu`, `Toast` |
| Chat | `Composer`, `MessageBubble`, `Markdown`, `TaskBlock`, `SubAgentCard`, `ApprovalCard`, `ThreadListItem` |
| Layout | `Sidebar`, `PageHeader`, `EmptyState` |
| Servers and secrets | `ServerCard`, `ServerConnect`, `AddServerModal`, `NodePicker`, `SecretList`, `SecretRow`, `SecretValueModal`, `EnvForm`, `ModelKeyForm`, `SealNote`, `NeedServerNotice`, `AgentIdentityForm` |

Primitives:

- **Button:** always a pill. `primary` (white fill), `accent` (orange, rare), `secondary` (hairline, fills on hover), `ghost` (text only), `danger` (red text, soft red on hover). Focus: 2px `--ring` with a 2px page-coloured gap.
- **Badge:** pill chip with a soft tinted fill, no outline. Tones `neutral`, `accent`, `ok`, `warn`, `err`.
- **Dot:** status dot. A pulsing dot gets a soft halo in its status colour.
- **Input / Textarea / Select:** 8px radius, `--input-border` outline, a slightly lighter edge on hover, accent edge plus a soft accent halo on focus.
- **Modal:** `--panel` fill, 22px radius, hairline, pop shadow. Bottom sheet on phones.
- **Menu:** `--raised` fill, 12px radius, hairline, pop shadow.

Design rules:

- **Key findings first.** Lead with the result in plain text. Raw tool logs sit behind a collapsed step.
- **Agent replies are plain text,** not bubbles, with a quiet action row underneath.
- **Steps are collapsible.** One line each; expand to see the tool call and time.
- **Borders over shadows.** Shadows only for menus, modals and the composer island.
- **Agent identity.** The user names their agent and picks an avatar shape and colour.

## Accessibility baseline

- Every interactive element is reachable by keyboard.
- A visible focus ring uses `--ring`.
- Text tokens meet 4.5:1 on `--bg`; `--input-border` meets 3:1.
- Modals have `role="dialog"`. Toasts use `role="status"`.
- Streaming text sits in a live region.
- Touch targets are at least 44px on touch devices.
