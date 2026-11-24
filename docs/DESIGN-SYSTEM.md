# Synus design system v2

Status: v2, 2026-11-24 (Phase 0 of the bot-first redesign). Replaces v1 of 2026-11-21; everything from v1 that is still true is kept below.

Source of truth: `web-panel/src/lib/styles/tokens.css`. Do not copy values from this page into code. Read the tokens file. Tailwind names live in `web-panel/tailwind.config.js`; helper classes in `web-panel/src/app.css`.

Per-component specs: [`docs/design/components/`](design/components/) (index in [`docs/design/README.md`](design/README.md)). Target UI: [`docs/specs/GROK-BOT-REFERENCE.md`](specs/GROK-BOT-REFERENCE.md). Live kit: `/dev/kit`.

## Principles

1. **Bot-first.** Synus is a team of long-lived, named bots. The sidebar lists bots, each chat belongs to a bot, and every screen answers "which bot, doing what". Admin pages are secondary and live under Settings.
2. **Calm, warm monochrome.** A warm near-black by default, a warm off-white light mode, hairline borders instead of shadows, small and quiet motion. Content leads; chrome stays out of the way. The look is our own (we follow Grok Bot's structure, never its art).
3. **One accent.** Orange, used sparingly: the single main action on a screen, focus, the odd highlight. Colour in bot avatars comes from the avatar palette, not the accent.
4. **Sentence case everywhere.** Buttons, headings, labels, menu items. No uppercase eyebrows.
5. **Tokens only.** No hex, no raw pixel font sizes, no raw z-index, no arbitrary `x-[...]` values when a token or Tailwind name exists. If a value is missing, add a token (additive), then use it.
6. **Accessibility floor.** Keyboard reachable, visible focus ring, 4.5:1 text, 3:1 controls and avatar fills, 44px touch targets, live regions for streaming text, reduced motion honoured.
7. **Names are stable.** Change values, add new names, **never rename or remove a token** (or a Tailwind name, or a `data-testid`): many components and the e2e specs depend on them.

---

## Design System Audit

Audit time: 2026-11-24, by grep over `web-panel/src`. Counts only, nothing fixed by the audit. Other Phase 0 builders were changing the same files while it ran (for example raw z-index went from 20 to 1 during the audit, and `text-[11px]` from 20 to 0), so treat every count as "at audit time 2026-11-24".

### Summary

| | |
| --- | --- |
| Components reviewed | 179 `.svelte` files in `src/lib/components` (223 `.svelte` in `src` incl. routes and `/dev/kit` sections) |
| Issues found | 14 issue types, about 650 flagged instances (322 of them are copy: "your agent" / "the agent") |
| Score | **66 / 100** |

Score breakdown: token coverage 18/25 (colours and z-index nearly clean, type sizes and inline styles drift), naming 12/20 (six duplicate component families, two `Switch`es), completeness 18/25 (primitives solid, `Select` has no error state, chat cards are being replaced), docs 8/15 (one summary page, no per-component docs before v2), accessibility 10/15 (good floor, but 245 raw `<button>`s bypass the shared focus/press styles and 18 headings use the no-op `text-lg`).

### Naming Consistency

| Issue | Components | Recommendation |
| --- | --- | --- |
| Three avatars | `Avatar` (initials, 1 import), `AgentAvatar` (now a thin wrapper over `BotAvatar`, 4 imports), `agents/AgentFace` (9 imports) | One `bots/BotAvatar`. Phase 1 swaps all callers, then the old three go. |
| Three "work" cards | `SubAgentCard` (2 imports), `agents/AgentCard` (2), `FindingsCard` (1); `TaskBlock` overlaps | One `cards/WorkCard` for any job; `TaskBlock` stays for step logs inside a run. |
| Four "no server" notices | `NoServerNotice` (1), `NeedServerNotice` (2), `NotReadyNotice` (1), `agent/AgentNotice` (7) | One `ServerNotice` with a `reason` prop (`none`, `needed`, `not_ready`, `offline`). |
| Two `ServersPanel`s | `components/ServersPanel` (servers page, settings) and `vault/ServersPanel` (vault) | Rename the vault one `VaultServersPanel` (new file; old path re-exports until callers move). |
| Three "Sessions" | `SessionsList` (chat sessions), `agent/SessionsTab` (Hermes sessions), `vault/SessionsPanel` (signed-in devices) | Name by object: `ChatSessions`, `AgentSessionsTab`, `DeviceSessions`. |
| Two `Switch`es | `Switch` (primitive) and `agent/Switch` (wrapper); new v2 code (`BotSettings`, `RoutineEditor`) imports the wrapper | Primitive `Switch` only; `agent/Switch` re-exports it until callers move. |
| "Agent" vs "bot" | 902 uses of the word "agent(s)" in `.svelte`; v2 files say "bot" | Components that show a bot use `Bot*`; "agent" stays only for helpers inside a run and Hermes internals. |
| Dead components | `ThreadListItem`, `EnvForm` | Already deleted at audit time (no file, no import). |
| Old token aliases | `--r-xl` (= `--r-island`), `.eyebrow` (= `.meta`), `--sidebar-w` (old shell) | Keep (never rename); prefer the new names in new code. |

### Token Coverage

| Category | Tokens defined | Hardcoded values found |
| --- | --- | --- |
| Colors | 26 theme colours + 4 status + 4 status soft + `--on-waiting` + 3 bubble + 20 avatar (each dark and light) | 23 hex in 7 `.svelte` files: 8 in `AgentIdentityForm` (old swatch list), 9 in `/dev/kit` sections (legacy-hex mapping demo, allowed), 2 each in landing `Hero`/`FinalCTA`, 1 `bg-[#fff]` each in `PreviewPanel` (iframe paper) and `vault/AccountProtection` (QR backing). 0 `rgba()`/`hsl()`. 58 arbitrary utilities that wrap a token, mostly one that already has a Tailwind name: `accent-[var(--accent)]` ×22, `border-[var(--input-border)]` ×8, `border-[color:var(--st-waiting)]` ×6, `hover:border-[var(--input-border-hover)]` ×5. |
| Spacing | `--sp-1..8` (4-48px) = Tailwind default scale | 39 arbitrary `m/p/gap-[...]`; 33 raw `padding/margin/gap: Npx` in `<style>` blocks. 362 arbitrary `x-[...]` utilities in 108 files overall (top prefixes: `text` 91, `border` 29, `max-w` 26, `accent` 22, `mt` 21, `grid-cols` 14). |
| Typography | 8 sizes (`micro` 11 … `display`), 3 weights, `--fs-meta`, `--fs-micro` | 68 `text-[Npx]` in 32 files: `16px` ×24, `12.5px` ×11, `12px` ×9, `13px` ×8, `10px` ×5, `17px` ×4, `26px` ×2, `11.5px` ×2, `32/28/15px` ×1 each. 18 `text-lg` (a no-op: the config replaces the size scale, so it renders at body size) in `agent/*Tab` and `vault/*`. 13 raw `font-size:` in `<style>` blocks. 62 inline `style="letter-spacing:0"` (redundant). |
| Z-index | 6 (`--z-base/sticky/panel/popover/modal/toast`) | 1 raw (`z-[1]` in `templates/TemplateCard`) vs 28 tokenised uses. At the start of the audit: 20 raw (`z-10/20/30/40/50`, `z-[60]`, `z-[70]`), migrated concurrently. |
| Radius | 9 (`--r-sm` … `--r-full`, `--r-xl` alias) | 2 `rounded-[...]` (`32px`, `2px`), 1 no-op `rounded-2xl` (`SettingsOverlay`), 2 raw `border-radius:` in `<style>`. |
| Shadow | 2 (`--pop-shadow`, `--island-shadow`) | 1 `shadow-[var(--pop-shadow)]` (use `shadow-pop`), 7 raw `box-shadow:` in `<style>` blocks. 0 Tailwind default shadows. |

Other structure counts: 127 inline `style=` + 5 `style:` directives in 65 files (most are computed sizes, palette colours by index, or the redundant letter-spacing above); 23 files with a `<style>` block (9 landing/legal, the rest app components incl. `Composer`, `Sidebar`, `Markdown`, `SettingsOverlay`, and v2 `ChoiceCard`, `WorkCard`, `RightPanel`). Raw form elements: 245 `<button>` in 88 files (vs 273 `<Button>`), 48 `<input>` in 36 files (mostly checkbox 19 and radio 4; vs 95 `<Input>`), 3 `<select>` (vs 16 `<Select>`), 9 `<textarea>` in 8 files (vs 9 `<Textarea>`). Many raw buttons are legitimate (icon buttons, list rows), but each one re-implements focus and press styles.

### Component Completeness

| Component | States | Variants | Docs | Score |
| --- | --- | --- | --- | --- |
| Button | ✅ hover, focus, active, disabled, loading | ✅ primary, accent, secondary, ghost, danger × sm/md/lg | ⚠️ this page only | 8/10 |
| Input | ✅ hover, focus, error, disabled, hint | ⚠️ one size | ⚠️ | 7/10 |
| Textarea | ✅ hover, focus, error, hint | ⚠️ one size | ⚠️ | 7/10 |
| Select | ⚠️ hint only, no error state | ⚠️ one size | ⚠️ | 5/10 |
| Segmented | ✅ pressed, focus | ✅ sm/md | ⚠️ | 7/10 |
| Badge | ⚠️ static only | ✅ neutral, accent, ok, warn, err | ⚠️ | 7/10 |
| Dot | ✅ running, waiting, done, error, idle, pulse | ⚠️ size is a raw number prop | ⚠️ | 7/10 |
| Switch | ✅ on, off, disabled | ⚠️ one size; duplicate wrapper | ❌ | 5/10 |
| Modal | ✅ open, focus trap, labelled, bottom sheet on phones | ✅ with/without description | ⚠️ | 8/10 |
| Menu | ✅ keyboard roving, checked, disabled | ✅ up/down, start/end | ⚠️ | 8/10 |
| Toast | ✅ info, success, warning, error (alert role) | ✅ | ⚠️ | 8/10 |
| Composer | ✅ idle, sending, disabled, attachments | ⚠️ no mic, no @mention, no drop zone (v2) | ⚠️ | 6/10 |
| ApprovalCard | ✅ pending, decided | ⚠️ not lettered, no collapse-to-choice | ⚠️ | 6/10 |
| TaskBlock | ✅ running, done, failed, collapsed | ⚠️ | ⚠️ | 6/10 |
| MessageBubble | ✅ streaming, done, failed | ⚠️ bot replies are plain text, no bubble (v1 rule) | ⚠️ | 6/10 |
| Sidebar | ✅ drawer under 768px | ❌ chat list, not bots; no folders, tiles, unread | ⚠️ | 4/10 |
| Avatar / AgentAvatar / AgentFace | ⚠️ | ❌ three overlapping components | ⚠️ | 3/10 |
| BotAvatar (v2) | ✅ status dot, unread dot, stacked | ✅ 8 shapes × 10 colours × sm/md/lg | ✅ spec + kit | 9/10 |
| ChoiceCard, WorkCard, SystemLine (v2) | ✅ built in Phase 0, unit tests | ✅ | ✅ spec + kit | 8/10 |

### Priority Actions

1. **Finish the avatar merge.** Point every `Avatar`, `AgentAvatar` and `agents/AgentFace` caller (14 imports) at `BotAvatar`; drop the hex swatch list in `AgentIdentityForm` (8 hex) once `LookPicker` replaces it.
2. **Kill the type-size drift.** Replace the 68 `text-[Npx]` with the scale (`16px`/`17px` → `text-base`, or add a `--fs-lead` token if a 16-17px step is really needed; `12.5px`/`12px` → `text-xs`/`text-meta`; `13px` → `text-sm`; `10px`/`11.5px` → `text-micro`) and the 18 no-op `text-lg` with `text-title` or `text-label`.
3. **Use named utilities, not wrapped tokens.** Swap the 58 `x-[var(--token)]` utilities for their Tailwind names (`border-input-border`, `hover:border-input-border-hover`, `border-waiting`, `bg-danger-soft`, `shadow-pop`; add an `accentColor` mapping so `accent-accent` replaces `accent-[var(--accent)]`), and drop the 62 redundant `style="letter-spacing:0"`.
4. **Merge the duplicate families** (notices → `ServerNotice`; work cards → `WorkCard`; `agent/Switch` → `Switch`; rename the vault `ServersPanel` and the three "Sessions"), keeping every `data-testid`.
5. **Copy pass: "bot", not "the agent".** 89 "your agent" (33 files) and 162 "the agent" (53 files) in `.svelte`, plus 71 in 24 non-test `.ts` files. Done in Phase 1 with the shell swap so the words match the new UI.
6. Move `<style>` blocks to utilities where they only restate tokens (raw `padding`/`font-size`/`box-shadow`); keep them for keyframes, `:global` markdown and landing art.
7. Give `Select` an `error` state matching `Input`/`Textarea`; route new icon buttons through `Button variant="ghost"` (or an `IconButton` primitive) instead of raw `<button>`.

---

## How to use the tokens

- **CSS variables:** `var(--bg)`, `var(--text)`, and so on. Works everywhere.
- **Tailwind:** `web-panel/tailwind.config.js` maps the same variables to utility names (tables below).
- **Theme switch:** set `data-theme="dark"` (default) or `data-theme="light"` on `<html>`. No per-component variants. First visit follows `prefers-color-scheme`.
- Do not hard-code colours, radii, font sizes, spacing or z-index in components.

## Tokens reference

### Colour: surfaces, text, accent

| Token | Tailwind | Dark | Light | Use |
| --- | --- | --- | --- | --- |
| `--bg` | `bg-bg` | `#131211` | `#f9f8f7` | Page background |
| `--sidebar` | `bg-sidebar` | `#171614` | `#f3f2f0` | Sidebar and rail |
| `--panel` | `bg-panel` | `#1a1917` | `#ffffff` | Modals, sheets, right panel |
| `--surface` | `bg-surface` | `#201f1d` | `#f0eeed` | Cards, composer |
| `--raised` | `bg-raised` | `#2b2927` | `#eae8e6` | Menus, chips, raised panels |
| `--hover` | `bg-hover` | `#23211f` | `#ebe9e7` | Hover state |
| `--active` | `bg-active` | `#2f2d2a` | `#e2e0dd` | Pressed or selected row, selected bot tile |
| `--border` | `border-border` | white 7.5% | ink 8% | Hairline dividers |
| `--border-strong` | `border-border-strong` | white 14% | ink 15% | Stronger edges, secondary buttons |
| `--input-border` | `border-input-border` | `#6e6b67` | `#8c8782` | Form control outlines (3:1 on the page) |
| `--input-border-hover` | `border-input-border-hover` | `#8e8b87` | `#6d6964` | Form control outline on hover |
| `--text` | `text-fg` | `#ffffff` | `#191817` | Main text |
| `--text-2` | `text-fg-2` | `#d4d4d4` | `#3d3a37` | Body copy under a heading |
| `--muted` | `text-muted` | `#a3a3a3` | `#5f5b57` | Secondary text, previews |
| `--subtle` | `text-subtle` | `#8e8b87` | `#6d6964` | Hints, timestamps, mono labels (4.5:1 on `--bg`) |
| `--accent` | `bg-accent`, `text-accent` | `#fa7500` | `#b34d00` | The main action, links, focus |
| `--accent-hover` | `bg-accent-hover` | `#ff8a24` | `#9c4300` | Hover on accent fills |
| `--accent-soft` | `bg-accent-soft` | orange 14% | orange 12% | Selected backgrounds, input focus halo |
| `--on-accent` | `text-on-accent` | `#131211` | `#ffffff` | Text on accent (dark text on bright orange keeps 6:1) |
| `--ring` | `ring-ring` (default ring) | orange 70% | `#b34d00` | Keyboard focus ring |
| `--inverse` | `bg-inverse` | `#f5f4f2` | `#191817` | Primary button fill |
| `--on-inverse` | `text-on-inverse` | `#131211` | `#f9f8f7` | Text on primary button |
| `--overlay` | `bg-overlay` | warm black 66% | ink 32% | Modal and sheet backdrop |
| `--pop-shadow` | `shadow-pop` | strong | soft | Menus and modals only |
| `--island-shadow` | `shadow-island` | soft | very soft | Floating islands (composer) |

### Colour: status

Muted, with a soft fill for chips. Only for status, never colour alone: pair with a word or icon.

| Token | Tailwind | Dark | Light | Meaning |
| --- | --- | --- | --- | --- |
| `--st-running` | `text-running`, `bg-running` | `#7ea6f2` | `#3563c9` | Working |
| `--st-waiting` | `text-waiting`, `bg-waiting` | `#e3a643` | `#a15c07` | Waiting for you |
| `--st-done` | `text-done`, `bg-done` | `#5cb87f` | `#2f7d4a` | Done |
| `--st-error` | `text-danger`, `bg-danger` | `#e8706a` | `#c2362b` | Failed |
| `--st-*-soft` | `bg-running-soft`, `bg-waiting-soft`, `bg-done-soft`, `bg-danger-soft` | 13% | 10% | Chip and halo fills |
| `--on-waiting` (v2) | `text-on-waiting` | `#131211` | `#ffffff` | Text on a solid waiting fill (count badges) |

### Colour: chat bubbles (v2)

| Token | Tailwind | Value | Use |
| --- | --- | --- | --- |
| `--bubble-user` | `bg-bubble-user` | `= --inverse` | User message pill (right) |
| `--on-bubble-user` | `text-on-bubble-user` | `= --on-inverse` | Text in the user pill |
| `--bubble-bot` | `bg-bubble-bot` | `= --surface` | Bot message bubble (left) |

### Avatar palette (v2)

Ten fills, each with a `-soft` tint (16% dark, 12% light) for tiles and halos. Fills keep 3:1 against `--bg` in both themes (light uses darker fills). Use them through `BotAvatar` or `colorVar(n)` in `$lib/bots/look.ts`; never paint the hex. The names are what `LookPicker` shows.

| # | Name | Token | Dark | Light |
| --- | --- | --- | --- | --- |
| 1 | ember (brand) | `--av-1` / `--av-1-soft` | `#fa7500` | `#c85d00` |
| 2 | coral | `--av-2` / `--av-2-soft` | `#e8706a` | `#c4473f` |
| 3 | amber | `--av-3` / `--av-3-soft` | `#e3a643` | `#a8740f` |
| 4 | moss | `--av-4` / `--av-4-soft` | `#5cb87f` | `#2f8a52` |
| 5 | teal | `--av-5` / `--av-5-soft` | `#3fb8aa` | `#1f8a7e` |
| 6 | sky (default) | `--av-6` / `--av-6-soft` | `#7ea6f2` | `#3563c9` |
| 7 | iris | `--av-7` / `--av-7-soft` | `#9d8cf0` | `#6a55d6` |
| 8 | rose | `--av-8` / `--av-8-soft` | `#e07bb8` | `#b8458a` |
| 9 | sand | `--av-9` / `--av-9-soft` | `#c9a27e` | `#8f6a45` |
| 10 | stone | `--av-10` / `--av-10-soft` | `#a3a3a3` | `#6d6964` |

**Shapes (8).** A distinct Synus motif: flat single-colour marks with **no faces or eyes** (owner decision). The original four `orb`, `square`, `blob`, `spark`, plus `diamond`, `hex`, `petal` (a leaf: two opposite corners round) and `ring` (an annulus). All drawn in a 40×40 box (`bots/BotAvatar.svelte`; `BotShape` in `$lib/bots/types.ts`). Old saved avatars map onto shape + nearest palette colour (`$lib/bots/look.ts`).

### Shape (radius)

| Token | Tailwind | Value | Use |
| --- | --- | --- | --- |
| `--r-sm` | `rounded-sm` | 6px | Tiny controls, focus outline |
| `--r-ctl` | `rounded-ctl` | 8px | Inputs, selects, textareas |
| `--r-md` | `rounded` / `rounded-md` | 10px | Default |
| `--r-card` | `rounded-card` | 12px | Cards, menus, bot tiles |
| `--r-lg` | `rounded-lg` | 16px | Large cards, bot bubbles |
| `--r-island` | `rounded-island` | 22px | Floating islands: composer, modals |
| `--r-xl` | `rounded-xl` | 22px | Old name, same as island |
| `--r-full` | `rounded-full` | pill | Buttons, chips, badges, user bubble |

### Spacing scale (v2)

4px base. The tokens match Tailwind's default spacing scale, so in markup use the Tailwind step; in CSS use the variable.

| Token | Value | Tailwind step | Typical use |
| --- | --- | --- | --- |
| `--sp-1` | 4px | `1` | Icon-to-text gap, dot offsets |
| `--sp-2` | 8px | `2` | Inside chips and rows, gap between stacked bubbles |
| `--sp-3` | 12px | `3` | Row padding, card inner gap |
| `--sp-4` | 16px | `4` | Card padding, panel section gap |
| `--sp-5` | 20px | `5` | Panel padding |
| `--sp-6` | 24px | `6` | Page gutter, between groups |
| `--sp-7` | 32px | `8` | Between sections |
| `--sp-8` | 48px | `12` | Empty states, page top |

### Type scale

- Font: Geist Variable for text, Geist Mono Variable for code and metadata. Both bundled (`@fontsource-variable`), nothing loads from a CDN.
- Weights: body 425 (`font-normal`), medium 525 (`font-medium`), strong 650 (`font-semibold`, headings, `<strong>`). Tokens `--fw-body`, `--fw-medium`, `--fw-strong`.
- Letter spacing: -0.01em for body (set on `body`, so never repeat it inline), -0.02em for headings.

| Tailwind | Size / line | Use |
| --- | --- | --- |
| `text-micro` (v2, `--fs-micro`) | 11px / 1.35 | Label chips, unread counts, timestamps in dense rows (bot list, tiles) |
| `text-meta` (`--fs-meta`) | 12px / 1.4 | Metadata, mono labels |
| `text-xs` | 12px / 1.5 | Small body, captions |
| `text-sm` | 13px / 1.5 | Secondary text, list previews, small buttons |
| `text-label` | 14px / 1.4 / 525 | Labels, bot names in rows, buttons |
| `text-base` | 15px / 1.6 | Body, chat messages |
| `text-title` | 20px / 1.3 / 650 | Page and panel titles |
| `text-display` | 34-56px / 1.04 / 650 | Landing only |

Not in the scale, and therefore no-ops: `text-lg`, `text-xl`, `text-2xl`. **Metadata labels** (`.meta`, old name `.eyebrow`): Geist Mono 12px, sentence case, `--subtle`, tabular numbers. Use for timestamps, counts, section labels, model names.

### Z-index ladder (v2)

Use these, never raw numbers.

| Token | Tailwind | Value | Use |
| --- | --- | --- | --- |
| `--z-base` | `z-base` | 0 | Normal flow |
| `--z-sticky` | `z-sticky` | 10 | Sticky headers, "new message" pill, composer |
| `--z-panel` | `z-panel` | 30 | Right panel, drawers and bottom sheets over content |
| `--z-popover` | `z-popover` | 50 | Menus, tooltips, mention menu |
| `--z-modal` | `z-modal` | 60 | Modals and their backdrop |
| `--z-toast` | `z-toast` | 70 | Toasts, skip links on focus |

### Sizes (v2)

| Token | Tailwind / prop | Value | Use |
| --- | --- | --- | --- |
| `--avatar-sm` | `BotAvatar size="sm"` | 24px | Chat header, system lines, stacked members |
| `--avatar-md` | `BotAvatar size="md"` | 40px | Bot list rows |
| `--avatar-lg` | `BotAvatar size="lg"` | 64px | Settings, template cards, tiles |
| `--tile` | `w-tile` | 76px | Pinned bot tile |
| `--sidebar-w2` | `w-sidebar2` | 300px | Bot-first sidebar |
| `--rail-w` | `w-rail` | 56px | Collapsed sidebar (avatars only) |
| `--col-w` | `max-w-col` | 768px | Chat column |
| `--panel-w` | `w-panel` | 360px | Right panel |
| `--sidebar-w` | `w-sidebar` | 260px | Old shell only; kept until Phase 1 swaps the shell |

### Motion

- Easing: `cubic-bezier(0.2, 0, 0, 1)` (`--ease`, Tailwind `ease-out`).
- Durations: `--dur-fast` 120ms (hover, press; `duration-fast`), `--dur` 160ms (default), `--dur-slow` 240ms (enter, `.rise`), `--dur-slower` 320ms (panels, sheets).
- Short fades and small slides only. Press feedback is a 0.98 scale (`.pressable`).
- A calm shimmer (`.shimmer`) on "Thinking…" and loading text.
- Reduced motion: animations and transitions collapse to instant; shimmer and press scale turn off.

### Helper classes (`app.css`)

- `.island`: surface fill, hairline, 22px radius, soft lift. Composer and floating panels.
- `.chip`: 30px pill for filters, tags and quick actions. `aria-pressed="true"` (or `aria-selected`) for the on state.
- `.meta` / `.eyebrow`, `.label`, `.page-title`, `.pressable`, `.shimmer`, `.rise`.

---

## Layout: the bot-first shell

Three columns on desktop:

```
| sidebar 300 (rail 56) | chat column, max 768, centred | right panel 360                                    |
| bots, folders, tiles  | header · timeline · composer  | tabs: Routines, Threads, Helpers, Files, Settings |
```

- **Sidebar** (`w-sidebar2`, `bg-sidebar`): "+" menu (New bot / New channel), search, pinned bot tiles, folders with bot and channel rows, Unassigned, then Settings and the user row at the bottom. Collapses to the **rail** (`w-rail`): avatars only, plus "+".
- **Chat column** (`max-w-col`, centred in the remaining space): header (avatar + name, panel toggle), timeline, composer island.
- **Right panel** (`w-panel`, `bg-panel`, `z-panel` when it overlays): collapsible; drill-in views (routine editor, settings) replace the tabs with a ‹ back header. No live screen view of the bot's computer (owner decision); bots send screenshots as images in chat.

Breakpoints (Tailwind defaults):

| Range | Layout |
| --- | --- |
| Mobile `< 768px` | The bot list is the root screen. Opening a bot pushes the chat as a full view with a back button. The right panel is a bottom sheet (`--overlay` backdrop, `z-panel`). |
| Tablet `768-1023px` (`md:`) | Sidebar + chat. The right panel opens as a sheet over the chat. |
| Desktop `≥ 1024px` (`lg:`) | Three columns. The panel pushes the chat column when there is room and overlays when there is not. |

Touch targets are at least 44px on touch devices (rows, tiles, icon buttons, the mic). Respect safe-area insets on the composer and sheets.

---

## Components

Components live in `web-panel/src/lib/components/`. Specs for v2 components: `docs/design/components/<Name>.md`. Every v2 component is shown in all its states on `/dev/kit`.

### Primitives (existing, keep)

| Group | Components |
| --- | --- |
| Basics | `Button`, `Input`, `Textarea`, `Select`, `Segmented`, `Switch`, `Badge`, `Dot`, `Spinner`, `Icon`, `Logo` |
| Overlays | `Modal`, `ConfirmModal`, `Menu`, `Toast` |
| Chat (v1) | `Composer`, `MessageBubble`, `Markdown`, `TaskBlock`, `SubAgentCard`, `ApprovalCard`, `FindingsCard`, `FileCard`, `ImageThumb` |
| Layout | `Sidebar`, `PageHeader`, `EmptyState`, `VirtualList` |
| Servers and secrets | `ServerCard`, `ServerConnect`, `AddServerModal`, `NodePicker`, `SecretList`, `SecretRow`, `SecretValueModal`, `ModelKeyForm`, `SealNote`, `NeedServerNotice`, `AgentIdentityForm` |

- **Button:** always a pill. `primary` (inverse fill, the usual call to action), `accent` (orange, rare), `secondary` (hairline, fills on hover), `ghost` (text only), `danger` (red text, soft red on hover). Sizes `sm`, `md`, `lg`; `loading`, `disabled`. Focus: 2px `--ring` with a 2px page-coloured gap.
- **Badge:** pill chip with a soft tinted fill, no outline. Tones `neutral`, `accent`, `ok`, `warn`, `err`.
- **Dot:** status dot. A pulsing dot gets a soft halo in its status colour.
- **Input / Textarea / Select:** 8px radius, `--input-border` outline, `--input-border-hover` on hover, accent edge plus a soft accent halo on focus. `error` and `hint` on Input and Textarea.
- **Switch:** 40×24 pill, inverse fill when on, `role="switch"`. Use the primitive, not `agent/Switch`.
- **Modal:** `--panel` fill, 22px radius, hairline, pop shadow, `--overlay` backdrop. Bottom sheet on phones.
- **Menu:** `--raised` fill, 12px radius, hairline, pop shadow, keyboard roving.

### v2 components (bot-first)

Built in Phase 0 as static components on `/dev/kit`, with props typed in `$lib/bots/types.ts`. The old components they succeed **stay in place until Phase 1 swaps them**; do not delete them in Phase 0.

| Component | Path | What it is | Succeeds | Spec |
| --- | --- | --- | --- | --- |
| `BotAvatar` | `bots/BotAvatar.svelte` | Shape + palette colour, sm/md/lg, status dot, unread dot, stacked mode for channels | `Avatar`, `AgentAvatar`, `agents/AgentFace` | [BotAvatar.md](design/components/BotAvatar.md) |
| `BotListItem` | `bots/BotListItem.svelte` | Sidebar row: avatar, name, label chip, time, one-line preview, unread | chat rows in `Sidebar`, `SidebarAgents` | [BotListItem.md](design/components/BotListItem.md) |
| `ChannelListItem` | `bots/ChannelListItem.svelte` | Sidebar row for a channel with stacked member avatars | (new) | [ChannelListItem.md](design/components/ChannelListItem.md) |
| `BotTile` | `bots/BotTile.svelte` | Pinned bot tile (76px) with name and label | (new) | [BotTile.md](design/components/BotTile.md) |
| `FolderHeader` | `bots/FolderHeader.svelte` | Collapsible folder heading with count | (new) | [FolderHeader.md](design/components/FolderHeader.md) |
| `RightPanel` (+ `PanelSection`, `PanelEmpty`) | `shell/` | Per-bot panel with tabs (Routines, Threads, Helpers, Files, Settings) and drill-in views | `PreviewPanel`, `agents/AgentsPanel`, `FilesPanel` (they become tabs) | [RightPanel.md](design/components/RightPanel.md) |
| `ChoiceCard` | `cards/ChoiceCard.svelte` | Any decision: title, subtitle, lettered A/B/C options, dismiss; collapses to the pick with ✓ | `ApprovalCard` (and clarify prompts) | [ChoiceCard.md](design/components/ChoiceCard.md) |
| `WorkCard` | `cards/WorkCard.svelte` | Any job: title, state pill, where, stats, actions | `SubAgentCard`, `agents/AgentCard`, `FindingsCard` | [WorkCard.md](design/components/WorkCard.md) |
| `SystemLine` | `cards/SystemLine.svelte` | Small centred line for bot-to-bot and routine events, expandable | (new) | [SystemLine.md](design/components/SystemLine.md) |
| `RoutineRow`, `RoutineList`, `SchedulePicker`, `RoutineEditor` | `routines/` | Routine rows with a human schedule; "When to run" rows with "Add another"; editor with Active toggle, Test run, Delete, name, instruction, run history | `ScheduleJobList`, `agent/JobForm`, `ScheduleTime.ts` UI | [RoutineEditor.md](design/components/RoutineEditor.md) |
| `LookPicker`, `BotSettings` | `bots/settings/` | Shape (8) and colour (10) picker with live preview; settings for name, label, instructions, look, notifications, placement, model, rules, reviewer (off by default), share as template | `AgentIdentityForm` | [BotSettings.md](design/components/BotSettings.md) |
| `ChannelHeader`, `ChannelMembers` | `channels/` | Channel title with stacked avatars; member list with "Add member" (cap 6 bots) | (new) | [ChannelHeader.md](design/components/ChannelHeader.md), [ChannelMembers.md](design/components/ChannelMembers.md) |
| `TemplateCard` | `templates/TemplateCard.svelte` | Avatar, name, author, 2-line description, Add | (new) | [TemplateCard.md](design/components/TemplateCard.md) |
| `TemplateGallery`, `TemplateReview`, `ShareTemplate` | `templates/` | Starter grid by category; install review (instructions, connectors, routines created paused); export file / unlisted link | (new) | [TemplateGallery.md](design/components/TemplateGallery.md), [TemplateReview.md](design/components/TemplateReview.md), [ShareTemplate.md](design/components/ShareTemplate.md) |
| `ComposerV2` (+ `MicButton`, `MentionMenu`, `DropZone`) | `composer/` | Pill composer, "Message <bot>", "+" attach, paste/drop files, @mention bots, round mic button | `Composer` | [ComposerV2.md](design/components/ComposerV2.md) |

Parallel builders were still landing some of these files (template gallery/review/share, the ComposerV2 parts) when this page was written.

---

## Patterns

### Chat timeline

- **User messages:** `bg-bubble-user text-on-bubble-user` pill, right-aligned (`rounded-full` on one line, `rounded-lg` when it wraps).
- **Bot messages:** `bg-bubble-bot` bubble, left-aligned, `rounded-lg`, no avatar on every message (the header says who it is). This replaces the v1 rule "agent replies are plain text, not bubbles". Long Markdown answers (code, tables) still render full-width inside one bubble.
- **Short multi-bubble replies.** Consecutive short bot messages stack as separate bubbles with an 8px gap, texting style, not one essay.
- **Centred timestamps** (`.meta`) between groups: "Today 1:55 PM", "Tuesday 11:13 PM". Not on every message.
- **`SystemLine`** for anything that is not a message: "Messaged <bot>", "Message from <bot>", "2 messages with 2 bots", "Created routine <name>", "Routine ran, nothing to report", "Started a fresh context". Small, centred, `text-subtle`, expandable when it has detail.
- **`ChoiceCard` for any decision** the bot needs: approvals, clarify questions, "Enable this routine?". Lettered options; after the pick it collapses to the chosen option with a ✓.
- **`WorkCard` for any job** that runs longer than a reply: helpers, delegated tasks, findings, PRs. The state pill uses status colours with a word.
- **Key findings first.** Lead with the result in plain text. Raw tool logs sit behind a collapsed step (`TaskBlock`), one line each; expand to see the tool call and time.
- Hover (or long-press) shows the quiet action row: copy, retry, more.

### Drafts, then approve

Bots research, draft and stage. Nothing is sent, posted, merged, spent or written to a system of record without an explicit yes in a `ChoiceCard`. The card says what will happen and to whom, and that nothing happens until you pick. The reviewer is **off by default** and can be switched on per bot in `BotSettings`.

### Quiet routines

Most routine runs produce nothing. A quiet run leaves at most a `SystemLine` (or nothing, with the run recorded in the routine's history); a bot posts only on exceptions. Routines a bot creates start **disabled** and arrive as a "Created routine" line plus an Enable `ChoiceCard`.

### Empty states

`EmptyState` / `PanelEmpty`: one line on what this is, one line on what to do, one primary action. No illustrations beyond a `BotAvatar` or an icon. Examples: "No routines yet. Ask Quill to check something on a schedule, or add one." / "No bots in this folder."

### Loading

- Text that is on its way: `.shimmer` ("Thinking…", "Loading routines…").
- Lists and cards: shimmer placeholder rows at the real row height (no spinners in lists). `Spinner` only inside a button (`loading`) or a small inline wait.
- Never shift layout when content arrives.

### Errors

- Say what happened and what to do, in plain words, with the real reason from the hub when there is one. Toasts for transient errors (`role="alert"`), inline `text-danger` under the field for form errors, a failed `WorkCard` or a folded failed-runs group in chat.
- Failed runs in a row fold into one group with a count. Always offer the next step (Retry, Open settings, Pick another model).

---

## Voice and copy

- Say **"bot"**, or better the bot's name: "Message Quill", "Quill is working", "Quill needs you". Not "the agent" or "your agent". "Agent" is kept only for helpers inside a run and for Hermes internals.
- Sentence case. Short. Lead with the result.
- Never invent urgency: no "Act now", no red unless something failed, no exclamation marks.
- Say what will and will not happen: "I won't send anything until you pick."
- Numbers over adjectives: "3 findings", "11 files changed", "$1.20 this month".

---

## Kit: `/dev/kit`

- Route: `web-panel/src/routes/dev/kit/+page.svelte`. Public, `noindex`, no app data. Shows every v2 component in all its states, with a theme toggle for dark and light.
- **Add a section:** create `web-panel/src/routes/dev/kit/sections/NN-Name.svelte` (NN is the two-digit order, e.g. `08-Settings.svelte`). The page picks it up with `import.meta.glob`, sorts by file name, and uses the part after `NN-` as the anchor and heading. Use mock props typed from `$lib/bots/types.ts`; no network calls. Show every state (empty, loading, long text, error, selected, unread, disabled) and check both themes.
- The a11y e2e spec covers `/dev/kit`; sign-off screenshots are taken light and dark at 375, 768 and 1440 wide.

---

## Migration notes (what Phase 1 swaps)

Phase 0 adds tokens, primitives and static v2 components only: no behaviour change, no deletion of components still in use, every `data-testid` kept. Then:

1. **Phase 1** replaces the shell in `(app)/+layout.svelte` with the three-column layout (`w-sidebar2` / `w-rail`, `max-w-col`, `w-panel`) and the bot-first `Sidebar` (tiles, folders, `BotListItem`, `ChannelListItem`); `SidebarAgents` folds in. `--sidebar-w` stays defined but unused.
2. **Phase 1** swaps `Avatar`, `AgentAvatar`, `agents/AgentFace` for `BotAvatar`, and `AgentIdentityForm` for `BotSettings` + `LookPicker`.
3. **Phase 1** moves `PreviewPanel`, `agents/AgentsPanel` and `FilesPanel` into `RightPanel` tabs; admin pages move under Settings.
4. **Phase 1** moves bot replies to `bubble-bot` bubbles and runs the copy pass ("your agent" / "the agent" → the bot's name or "bot").
5. **Phase 2** swaps `ScheduleJobList` / `agent/JobForm` for `RoutineEditor`; `/scheduled` becomes "Server jobs (legacy)".
6. **Phase 3** swaps `ApprovalCard` → `ChoiceCard` and `SubAgentCard` / `agents/AgentCard` / `FindingsCard` → `WorkCard` in the timeline, and wires `SystemLine` and `@mention` live.
7. Replaced components are deleted only after their callers and specs have moved, in the same commit set.

## Accessibility baseline

- Every interactive element is reachable by keyboard; tab lists use roving focus (`shell/panel.ts`).
- A visible focus ring uses `--ring`.
- Text tokens meet 4.5:1 on `--bg`; `--input-border` and avatar fills meet 3:1.
- Modals have `role="dialog"` and trap focus. Toasts use `role="status"` (errors `role="alert"`).
- Streaming text sits in a live region.
- Status is never colour alone; avatar status and unread dots have text equivalents.
- Touch targets are at least 44px on touch devices.
