# ComposerV2 (design system v2, Phase 0)

Files (all in `web-panel/src/lib/components/composer/`):

| File | What |
| --- | --- |
| `ComposerV2.svelte` | The target composer, as a visual composition (not wired to the hub) |
| `MicButton.svelte` + `recorder.ts` | Voice recording: round mic button, and the state machine around getUserMedia/MediaRecorder |
| `MentionMenu.svelte` + `mentions.ts` | The `@mention` popup, plus ranking and caret-token helpers |
| `DropZone.svelte` + `files.ts` | Drag-and-drop overlay, plus paste/drop file helpers |
| `*.test.ts` | Unit tests for the three `.ts` modules |

Kit: `/dev/kit#Composer` (`web-panel/src/routes/dev/kit/sections/11-Composer.svelte`).

## Problem

In the bot-first shell you talk to one bot at a time, so the composer should read like a message to a person: "Message Gus".
Voice is first-class (GROK-BOT-REFERENCE 3b: a black round mic on the right). You hand work between bots by `@mentioning` them.
Files arrive by paste and drag, not only through the "+" picker. Today's `Composer.svelte` has none of mic, mentions, paste or
drop. It has a chips row (project, server, model, Fast/Deep, Keep working, Bypass) that the bot-first shell moves into the
bot's settings and the right panel.

## Existing patterns reused

- `.island` (surface, hairline, `--r-island`, `--island-shadow`) for the shell, the same as `Composer.svelte`.
- `UploadChip.svelte` for pending files (its props fit: `file`, `status`, `onremove`).
- `uploadProblem()` from `$lib/util/files` (20 MB limit) through `splitUploadable()`.
- The Send/Stop buttons copy `Composer.svelte`: a 36px round `bg-inverse` Send with `arrow-up`, an outlined Stop.
- Enter sends, Shift+Enter adds a new line, `isComposing` is respected, and a 16px field on phones (no iOS zoom).
- `BotAvatar` (`$lib/components/bots/BotAvatar.svelte`, `size="sm"`) in mention rows.

## Props

### ComposerV2

| Prop | Type | Default | Notes |
| --- | --- | --- | --- |
| `botName` | `string` | required | Placeholder "Message {botName}", aria-label |
| `bots` | `BotSummary[]` | `[]` | Who can be mentioned. Empty turns mentions off |
| `running` | `boolean` | `false` | Shows Stop, placeholder "Add a message — {bot} will pick it up" |
| `onsend` | `(text, files: File[]) => void \| boolean \| Promise<…>` | required | Return `false` to keep the draft. A throw keeps the draft and shows the message |
| `onstop` | `() => void` | | |
| `disabled` | `boolean` | `false` | |
| `initialText`, `initialFiles` | | | Starting draft (kit, prefill) |
| `previewMention` | `boolean` | `false` | Kit only: open the menu for `initialText` without focus |
| `micPreview` | `RecorderSnapshot` | | Kit only: draw the mic in this state |
| `micEnv` | `RecorderEnv` | real browser | Fake mic for tests and the kit |
| `maxRecordMs` | `number` | 120000 | |

Method: `focus()`.

### MicButton

| Prop | Type | Default |
| --- | --- | --- |
| `maxMs` | `number` | `120_000` (stops by itself) |
| `disabled` | `boolean` | `false` |
| `env` | `RecorderEnv` | `browserEnv()` |
| `preview` | `RecorderSnapshot` | (kit only) |
| `inlineMessage` | `boolean` | `true`. Set it to false when the parent shows `onerror` text itself (ComposerV2 does) |
| `onrecorded` | `(blob: Blob, durationMs: number) => void` | |
| `onstatechange` | `(s: RecorderSnapshot) => void` | |
| `onerror` | `(message: string \| null) => void` | |

Methods: `stop()`, `cancel()`.

`recorder.ts` exports `Recorder` (`start`, `stop`, `cancel`, `reset`, `tick`, `checkPermission`, `dispose`, `snapshot`),
`browserEnv`, `isSupported`, `pickMimeType`, `classifyError`, `ERROR_TEXT`, `formatElapsed`, `voiceFile(blob, at?) → File`,
`DEFAULT_MAX_MS`, and types `RecorderState`, `RecorderError`, `RecorderSnapshot`, `RecorderEnv`, `MediaRecorderLike`,
`MediaRecorderCtor`, `MicPermission`.

State machine: `idle → requesting → recording → stopping → idle`. Any step can go to `error`
(`unsupported | denied | no-device | failed`). `cancel()` from `requesting` or `recording` goes back to `idle` and emits
nothing. A stream that arrives after a cancel is released at once. Clicking from `denied`/`failed` retries. `unsupported`
stays unsupported.

### MentionMenu

| Prop | Type | Notes |
| --- | --- | --- |
| `query` | `string` | Text after "@" |
| `bots` | `BotSummary[]` | |
| `id` | `string` | Listbox id, used for the textarea's `aria-controls` |
| `activeId` | `string` (bindable) | The highlighted option id, used for `aria-activedescendant` |
| `limit` | `number` | Default 8 |
| `onselect` | `(bot) => void` | |
| `onclose` | `() => void` | Escape |

Methods: `handleKey(e): boolean` (the textarea forwards its keydown; true = used) and `count()`.

`mentions.ts`: `rankBots(bots, query, limit?)`, `mentionScore`, `mentionHandle(bot)`,
`activeMention(text, caret) → {start, query} | null`, `insertMention(text, start, caret, handle) → {text, caret}`.
Ranking: name prefix (also the name with spaces removed), then a word start in the name, then a label prefix or word start, then
contains (name, then label). It ignores case and accents, and ties keep the input order. An "@" only counts at the start, after
whitespace, or after an opening bracket or quote (so `me@mail.com` is not a mention), and the query may not contain spaces.

### DropZone

| Prop | Type | Notes |
| --- | --- | --- |
| `onfiles` | `(files: File[]) => void` | |
| `disabled` | `boolean` | |
| `label` | `string` | Default "Drop files to attach" |
| `active` | `boolean` | Kit only: force the overlay |
| `children` | `Snippet` | |

`files.ts`: `hasFiles(dt)`, `filesFromTransfer(dt)`, `pasteFiles(e, at?) → File[]` (a pasted "image.png" is renamed
`pasted-YYYY-MM-DD-HHMMSS.png`), `pasteHasText(e)`, `nameFor(file)`, `splitUploadable(files) → {ok, problems}`.

## Variants and states (all in the kit)

- **Idle:** the mic is in the right slot (`bg-inverse` circle).
- **With text or files:** the mic slot becomes Send (inverse, arrow up).
- **Mention open:** a `bg-raised` card above the island, aligned left, with avatar, name and label rows. The active row uses
  `bg-active`.
- **Files attached:** a row of UploadChips above the field. Files over 20 MB are refused with an inline note.
- **Recording:** a red dot, a mono timer `0:12` in `danger`, and the button turns `danger-soft` with a stop square and a
  pulsing ring. Under reduced motion the ring is a static 4px halo.
- **Requesting:** "Allow mic…" while the browser prompt is up.
- **Running, empty:** Stop takes the Send/mic slot.
- **Running with text:** an outlined Stop sits beside Send (the message steers the run).
- **Mic unsupported, blocked, or no device:** a muted slashed mic plus a one-line note under the field. Unsupported is
  `aria-disabled`. Blocked and no device retry on click.
- **Drop overlay:** fills the area, `rounded-island`, 2px dashed `border-strong`, "Drop files to attach".
- **Phone width (375px):** the same layout. The chips wrap and the menu is clamped to the island width.

## Tokens

`--surface`/`.island`, `--raised`, `--active`, `--hover`, `--border`, `--border-strong`, `--inverse`/`--on-inverse`,
`--st-error`/`--st-error-soft` (recording), `--text`, `--text-2`, `--muted`, `--subtle`, `--ring`, `--r-island`, `--r-card`,
`--r-ctl`, `--r-full`, `--pop-shadow`, `--z-popover`, `--fs-micro`, `--fs-meta`, `--avatar-sm`, `--ease`.
Nothing is hard-coded except a few icon pixel sizes.

## Accessibility

- **Textarea:** `role="combobox"`, `aria-autocomplete="list"`, `aria-haspopup="listbox"`, `aria-expanded`, `aria-controls`
  (listbox id) and `aria-activedescendant` (active option) while the menu is open.
- **Menu keys:** ArrowUp/ArrowDown wrap around, Enter or Tab picks, Escape closes. The menu stays closed for that "@" until
  the token changes. Mouse rows use `mousedown` preventDefault so focus never leaves the field. A polite status reads
  "3 bots".
- **Mic button:** `aria-pressed` while requesting or recording. Its label changes ("Record a voice message", "Stop recording,
  0:12 of 2:00", "Voice messages unavailable"), and the error text is in `title` and in the note.
- **Mic live region:** a polite region says "Recording 0:00. Press Escape to discard.", then "Recording 0:10" every 10
  seconds (not every second, which would be too noisy), "Voice message recorded, 0:12", "Recording discarded", or the error.
  The visible timer is `aria-hidden`.
- **Escape while recording:** discards (a window listener, with stopPropagation).
- **DropZone:** a `role="group"` wrapper with a label. A polite status says "Drop files to attach" on enter and
  "Attached report.pdf" / "Attached 3 files" on drop.
- **Focus:** every button has an aria-label and a visible `--ring` outline.

## Wiring plan for Phase 1 (into `Composer.svelte`)

Keep `Composer.svelte`'s props, send payload, mission/Bypass logic and pickers. Add the parts as follows:

1. **Imports:** `DropZone`, `MentionMenu`, `MicButton` from `./composer/…`; `activeMention`, `insertMention`,
   `mentionHandle`; `pasteFiles`, `pasteHasText`, `splitUploadable`; `voiceFile`.
2. **New props:** `botName?: string` and `bots?: BotSummary[]`. The placeholder becomes
   `placeholder ?? (running ? \`Add a message — ${botName} will pick it up\` : botName ? \`Message ${botName}\` : 'Message Synus')`.
   This replaces the current steer placeholder logic. Keep the page-supplied `placeholder` override.
3. **Attachments:** replace the loop in `onfiles()` with `addFiles(list)`, which calls `splitUploadable` and then
   `toast.warn(p)` for each problem (keep the toast there, not the inline note). Use it from three places: the file input,
   `onpaste`, and `<DropZone onfiles={addFiles}>`.
4. **DropZone:** wrap the outer `.island` div. Its markup stays the same, and DropZone adds only `relative`.
5. **Paste:** add `onpaste` on the textarea: `const got = pasteFiles(e); if (got.length) { addFiles(got); if (!pasteHasText(e)) e.preventDefault(); }`.
6. **Mentions:** add `caret` state, kept up to date on input, keyup, click and select. Then add
   `mention = $derived(bots?.length ? activeMention(text, caret) : null)`, `dismissedAt`, `focused`, and the textarea
   combobox attributes. In the existing `onkeydown`, check `if (menuOpen && menu?.handleKey(e)) return;` first. Render
   `MentionMenu` absolutely above the island: `bottom-full left-2 mb-2 z-popover`. Note that the model picker `Menu` already
   uses `z-popover`, and the two never show at the same time.
7. **Right slot:** today there is a Stop button (when running) next to an always-visible Send. Change it to: `canSend` shows
   Send, otherwise `running` shows Stop, otherwise `<MicButton inlineMessage={false} onrecorded={(b) => attachments = [...attachments, voiceFile(b)]} onerror={…} onstatechange={…}/>`.
   Keep the outlined Stop next to Send while `running && canSend`. Keep the mic mounted while it is recording, even if text
   appears.
8. **Mic notes:** show them as a one-line `text-micro text-muted` row under the field. Do not use a toast: the message persists.
9. **Tests:** e2e for paste (dispatch a `paste` with a DataTransfer), drop, mention keyboard pick, and a mic that records with
   a fake env. The e2e tests go through `micEnv` (add the same prop to Composer) or `page.addInitScript` stubbing
   `navigator.mediaDevices` and `MediaRecorder`.
10. **Out of scope for Phase 1:** whether the chips row stays or moves into bot settings is a shell decision.

## Voice, Phase 4

Until the hub has `POST /api/transcribe` (audio in, text out, through the hub LLM proxy so no key is in the browser), the mic
only yields a Blob. The composer attaches it as `voice-YYYY-MM-DD-HHMMSS.webm` (or `.m4a` on Safari) and it goes through the
normal `/api/files` upload. Phase 4 plan: `onrecorded` uploads to `/api/transcribe` and puts the text in the field
(editable), keeping the audio as an optional attachment. The "Transcribing…" state is a new `Recorder` consumer state. The
recorder itself does not change.

## Open questions

1. **Mention handle:** the display name ("@Analytics Agent ") is inserted. The hub needs to resolve mentions by name, or by a
   slug or id. A stable `handle` field on `BotSummary` would be cleaner. I didn't add one because `types.ts` is shared.
   Today `mentionHandle()` is the single place to change.
2. **Mentions in the sent payload:** should `onsend` also carry the resolved bot ids (`mentions: string[]`)? Phase 0 sends
   text only.
3. **Voice while a run is going:** the right slot shows Stop, so there is no mic while running. Should the mic stay next
   to Stop instead?
4. **Max duration:** 2 minutes. Should it depend on the transcription cost?
5. **Mention scope in a channel:** should it be channel members only, or all bots? The caller passes `bots`, so this is a
   page decision.
6. **The "+" button:** it opens the file picker directly. Grok's "+" is a menu (files, screenshot, connectors). This could
   become a `Menu` later.
