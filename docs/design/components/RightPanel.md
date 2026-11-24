# RightPanel (+ PanelSection, PanelEmpty)

Status: Phase 0 (design system v2). Built and shown on `/dev/kit` (section `RightPanel`), not wired into any screen yet.

Files:

- `web-panel/src/lib/components/shell/RightPanel.svelte`
- `web-panel/src/lib/components/shell/PanelSection.svelte`
- `web-panel/src/lib/components/shell/PanelEmpty.svelte`
- `web-panel/src/lib/components/shell/panel.ts`: types `PanelTab`, `PanelBack`, `PanelMode`, plus pure helpers (`nextTabIndex`, `countText`, `shouldCloseSheet`, `DOCK_QUERY`)
- `web-panel/src/lib/components/shell/RightPanel.test.ts`
- Kit: `web-panel/src/routes/dev/kit/sections/04-RightPanel.svelte`

## Problem

The bot-first shell needs one right-hand region for a bot's routines, threads, helpers, files and settings, and for file previews. Today there are two separate right panels, each with its own width, header, close button, sheet code and Escape handling. The chat page has to decide between them by hand. They also drift: the agents sheet uses `bg-black/40`, which does nothing because the palette has no black, so it has no visible backdrop.

## Existing patterns

| | `PreviewPanel.svelte` | `AgentsPanel.svelte` (+ chat page wrapper) |
| --- | --- | --- |
| Desktop | `md:w-[min(50%,56rem)] md:min-w-[22rem]`, `border-l` | wrapper `<aside>` `w-[min(40%,32rem)] min-w-[20rem]`, `border-l` |
| Small screens | `fixed inset-0 z-40`, full screen under `md` | bottom sheet `max-h-[85dvh] min-h-[50dvh] rounded-t-xl`, plus a `full` layout at `z-50` |
| Header | `h-12`, name + meta, Preview/Code `role=tablist` (no arrow keys), actions, × | title + summary + controls, full-screen toggle, × |
| Escape | none | backs out of a detail first, then closes |
| Focus | none | traps Tab in the sheet, focuses the first control, restores focus on close |
| Arbitration | `chat/[id]/+page.svelte`: the preview wins the side slot (and the phone screen) when both are asked for; `agentsFull` hides the preview | |

What RightPanel keeps: the `h-12` header with a hairline, the 50% / 56rem preview width, the 85dvh sheet, "Escape backs out of a detail, then closes", and the focus trap.
What it changes: one breakpoint (1024px, not 768px), one width token (`--panel-w`), the overlay token, the `z-panel` layer, and real tabs.

## Props

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `tabs` | `PanelTab[]` = `{ id; label; count?; icon? }[]` | `[]` | `icon` is an `Icon` name. Unknown names are ignored. A count above 99 shows as `99+`, and 0 shows nothing. |
| `active` | `string` (bindable) | `''` | Falls back to the first tab when empty or unknown. |
| `open` | `boolean` (bindable) | `true` | The » / × button, the overlay, Escape (sheet) and drag-down all set it to `false`. Nothing renders when it is false. |
| `title` | `string?` | | Header text when there are no tabs. Always the accessible name (falls back to `back.label`, then "Side panel"). |
| `wide` | `boolean` | `false` | Docked: `min(50%, 56rem)` with `min-w-[22rem]`. Sheet: a fixed 85dvh height. |
| `back` | `{ label; onback }?` | | Drill-in header (‹ label). It replaces the tabs while set. |
| `onsettings` | `() => void` | | Shows a gear button (`settingsLabel`, default "Panel settings"). |
| `onclose` | `() => void` | | Called after `open` becomes false. |
| `mode` | `'auto' \| 'docked' \| 'sheet'` | `'auto'` | `auto` uses `matchMedia('(min-width: 1024px)')`. |
| `contained` | `boolean` | `false` | Sheet only. Uses `absolute` instead of `fixed`, with no portal and no inert background. Meant for the kit's phone frame. |
| `class` | `string` | | Added to the panel element. |

Snippets:

- `children(activeId: string)`: content for the active tab.
- `panel(tab: PanelTab)`: alternative to `children`. It receives the active tab object and wins when both are given.
- `actions()`: extra header buttons, placed left of the gear and the close button. Use 32px round ghost buttons (`grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg`).

**PanelSection**: `title`, `meta?` (mono count after the title), `onadd?` + `addLabel?` (a "+" button), `actions?` snippet, `children`. It is a `<section aria-labelledby>` with an `h3`.

**PanelEmpty**: `icon?`, `line`, `hint?`, `action?: { label; onclick }` (rendered as a `.chip`).

data-testids: `right-panel` (the aside or dialog, with `data-mode="docked|sheet"` and `data-wide`), `right-panel-tab` (`data-tab=<id>`), `right-panel-close`, `right-panel-back`, `right-panel-settings`, `right-panel-body`, `right-panel-sheet` (the sheet layer), `right-panel-overlay`, `right-panel-handle`, `panel-section`, `panel-section-add`, `panel-empty`, `panel-empty-action`.

## Variants

1. **Docked, tabs** (≥1024px): an `<aside>` with `w-panel` (`--panel-w`, 360px), `border-l border-border`, `bg-bg`, full height. The header holds the tabs (pill buttons; the selected one is `bg-raised`), then actions, gear and ». Tabs scroll sideways with no scrollbar, and the active tab is kept in view by setting `scrollLeft` (never `scrollIntoView`, so the page does not jump).
2. **Docked, title**: no tabs, an `h2` title. Used for previews.
3. **Wide**: a preview column at `min(50%, 56rem)`.
4. **Drill-in**: `back` set. The header becomes "‹ Routine". The body role changes from `tabpanel` to `region`.
5. **Sheet** (<1024px): a layer (`fixed inset-0 z-panel`, portalled to `<body>`) with a `bg-overlay` button behind and a `role=dialog aria-modal` section: `bg-panel rounded-t-island border-t shadow-pop`, `min-h-[50%] max-h-[85dvh]`, and a 36×4px drag handle on top. The close button shows × instead of ».

## States

- Open / collapsed (`open`). The parent shows its own "show panel" control when collapsed. In Phase 1 that is a header button in the chat.
- Tab selected / hover / focus-visible (global 2px ring).
- Count badge: `text-micro`, `bg-surface` (`bg-active` when selected).
- Empty: `PanelEmpty` inside the tab.
- Drill-in: `back`.
- Dragging (sheet): follows the pointer down. Release past 96px, or a fast flick (>0.6px/ms and >24px), closes the sheet. Otherwise it springs back.

## Tokens

`--panel-w` (`w-panel`), `--z-panel` (`z-panel`), `--overlay` (`bg-overlay`), `--bg`, `--panel`, `--surface`, `--raised`, `--hover`, `--active`, `--border`, `--border-strong`, `--text`/`--text-2`/`--muted`/`--subtle`, `--r-island` (sheet top), `--r-card` (rows), `--r-full` (tabs and buttons), `--pop-shadow`, `--fs-micro`, `--ease`, `--dur*`. No raw colours or z-index numbers.

## Accessibility

- Tabs follow the APG tabs pattern: `role=tablist` (named by the panel title), `role=tab` with `aria-selected`, roving `tabindex` (0 on the selected tab, -1 on the rest), and `aria-controls` pointing at the single body (`role=tabpanel`, `aria-labelledby` = the active tab). Left/Right wrap, Home/End jump, and selection follows focus (automatic activation).
- The body has `tabindex=0` so a scrollable panel with no controls can still be reached and scrolled by keyboard.
- Drill-in: when focus was inside the panel, entering a sub-view moves focus to the back button, and going back moves it to the active tab.
- Sheet: `registerModal` makes the rest of the page inert. Focus goes to the active tab (or back, or the first control), Tab is trapped with `trapTab`, and focus returns to the opener on close. Escape goes back from a drill-in first, then closes. The overlay button has `tabindex=-1` and the label "Close panel". The drag handle is `aria-hidden`; the close button is the accessible way out.
- Docked: Escape inside a drill-in goes back. It never closes the docked column, which is not modal.
- Motion: every transition uses `dur()`, and smooth tab scrolling is turned off under `prefers-reduced-motion`.
- Close labels: "Hide panel" (docked) and "Close panel" (sheet).

## Phase 1: how PreviewPanel and AgentsPanel move in

The chat page stops arbitrating two asides and renders one `<RightPanel>`. Its tabs come from the context:

- Bot chat: `Routines · Threads · Helpers · Files · Settings` (counts on Routines due, Helpers running, Files made). The gear opens Settings. An `actions` button opens the bot's screen.
- **AgentsPanel becomes the Helpers tab.** Its `layout` prop goes away: RightPanel owns the side/sheet chrome, the close button and the focus trap, so AgentsPanel keeps only its header summary, controls and list. Its detail view (`selected`) becomes a drill-in through `back = { label: agent.name, onback }`, which also covers its "Escape backs out of a detail" rule. The `full` layout stays a separate full-screen route/overlay. A "Full screen" action in `actions` opens it.
- **PreviewPanel becomes panel content in `wide` mode.** Opening a file sets `wide`, `title = file.name` and `back = { label: 'Files', onback }` when it was opened from the Files tab. It can also be a transient "Preview" tab that is added while a file is open. Preview/Code and Desktop/Mobile move into `actions`. Copy, Download, Open and Close stay as actions too. PreviewPanel loses its own `<aside>`, its `fixed inset-0` and its close button. Under 1024px the preview becomes an 85dvh sheet instead of a full screen.
- Arbitration becomes data: the existing rule "the preview wins the slot" maps to "a preview pushes the panel to wide on the Files/Preview tab". The panel's `open` and `active` live in a small store (per chat), the same way `agentsPanel` does now.

## Open questions

1. Breakpoint: the shell uses 1024px. The old panels switch at 768px. Is a tablet at 768-1023px better served by a sheet or by a narrower docked column?
2. Should the docked panel be resizable (drag the left hairline), and should its width be remembered?
3. Should the preview be a transient tab or a drill-in of Files? The kit shows it as a titled wide panel. Either fits the API.
4. Should the "<Bot>'s screen" live thumbnail (reference 3c) be a pinned block above the tabs? It would need a `top` snippet, which has not been added.
5. Activation: automatic (current) versus manual (Enter/Space) if a tab's content turns out to be expensive to mount.
6. Should `PanelTab` move into `$lib/bots/types.ts` in Phase 1? For now it is local in `shell/panel.ts`.
