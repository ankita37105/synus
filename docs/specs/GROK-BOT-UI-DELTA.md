# Grok Bot UI vs Synus: what to change

Written 2026-12-01. Sources: the 24 guides at grok.com/guides/bot (5 new since GROK-BOT-REFERENCE.md:
voice, admins, founders, SEO/AEO, video editing), the official docs at docs.x.ai/grok-bot/* (the
`docs.grok.com` host redirects there), and third-party write-ups (learncursor.dev group chats, ando.so
multi-bot teams, composio.dev setup guide, metagrok). Raw text is in `.scratch/grok/new/` and `.scratch/grok/docs/`.
Screenshots are in `.scratch/grok/img2/` (names below). Everything is described in our own words. Do not
copy their art, copy or the two-eye faces (Synus avatars have no eyes today, keep it that way).

How to read the numbers: Grok's screenshots are retina crops of different window sizes, so px values are
**approximate CSS px at a 14 px body**, taken from `ui-light-settings-panel-description.jpg` (1x, 1400 px
window) and cross-checked against `ui-light-sidebar-folders-handoff-lines.jpg` (2x). Ratios are more
reliable than px.

## 0. Verdict in five lines

1. The Synus bot-first shell (sidebar, tiles, folders, bubbles, system lines, choice/work cards, routines,
   channels) is already close to Grok in structure and in numbers. Do not rebuild it.
2. Biggest visible gap: **the chat header and right panel are crowded** (7 tabs, 6 header buttons) where Grok
   shows one centred name pill and one panel icon.
3. Biggest missing screen: the **bot-to-bot pair view** ("Sell Bot ⇄ Yap Bot", read-only, "Close Chat").
4. Biggest missing capability: **voice** (a call, voice memos with waveform) and **per-message hover actions
   with emoji reactions**.
5. Group chat differs on purpose: Grok lets the bots decide who answers, Synus has a lead bot. Keep the
   lead (more predictable) but make "who is answering" much more visible.

---

## 1. Screen by screen

Screenshot key: `ui-*` real app UI, `art-*` marketing art (not UI, shows card styles), `diagram-*`.

### 1.1 Window and layout
Shots: `ui-sidebar-1to1-chat-light-alfred.png`, `ui-light-settings-panel-description.jpg`, `ui-dark-sidebar-7-bots-dark-chat-swarm.png`

| | Grok | Synus now | Change |
|---|---|---|---|
| Columns | sidebar ~21-28% of window (~300 px at 1400), chat fluid, right panel ~384 px (27%) | `--sidebar-w2: 300px`, `--panel-w: 360px` (`lib/styles/tokens.css`) | Matches. Bump `--panel-w` to 380. |
| Chat column | bubbles max ~640 px (45% of a 1400 window), centred, left edge of bots at column left | `--col-w: 768px`, bot bubble `sm:max-w-[88%]` (`MessageBubble.svelte:163`) | Cap bot and user bubbles at `min(88%, 640px)`; 768 column with 88% reads wide. |
| Surfaces | light: page #fdfdfd, sidebar one step greyer with 1 px hairline, bubbles #f1f1f1, user pill #111. Dark: page ~#0b0b0b, bubbles ~#2a2a2a, user bubble a lighter grey (not white) | dark warm near-black `#131211`, user bubble = `--inverse` (near-white) in dark (`tokens.css:57`) | Optional: user bubble in dark = `--raised` lifted 6%, not white. White-on-black is the loudest thing on screen in Synus dark. |
| Window chrome | traffic lights, no title bar, one hairline between columns | web app | n/a |
| Attention | sidebar distinguishes Needs attention / Unread / Working-typing | `STATUS_TEXT` + unread count (`BotListItem.svelte:5-24, 100-124`) | Matches. |

### 1.2 Sidebar
Shots: `ui-sidebar-7-bots-previews-red.png`, `ui-light-sidebar-folders-handoff-lines.jpg`, `ui-plus-menu-new-bot-new-channel.png`, `ui-light-account-menu-and-screen-panel.jpg`

Grok (new build, `ui-sidebar-*`): top row = 44 px outlined **circle buttons** for Search and "+" (the search field
became an icon that opens the palette); rows only (no tiles) when the roster is small; each row = 32-36 px avatar,
name 15 px / 500, preview 13 px grey single line, time top-right 12 px grey; selected row = full-width rounded
(~14 px) fill, no border; row pitch ~57-60 px. Bottom = an **outlined pill "Connect apps"** (38 px tall) beside a
34 px round account avatar. Older build (`ui-light-sidebar-folders-handoff-lines.jpg`): search *field* (32 px,
grey, radius 10), **pinned tiles 4 across** (avatar ~64 px, name 12 px centred, label chip under it), section
headers in small grey text with count at the right and "Unassigned" faded, "Plugins" + user row at bottom.
"+" menu: **New Bot** (robot icon) / **New Channel** (# icon), 220 px wide menu, radius 12, 40 px rows.
User menu: Get app, Settings, About, Help Center, Send Feedback, divider, Log out (6 rows, 36 px, icon left).

Synus now (`shell/BotSidebar.svelte`): logo + compose + "+" + collapse (456-475), search field h-8 (483-490),
pinned tiles `grid-cols-3` (496), folders, hidden bots, "More unreads" pill (593), then a **Main nav** with Inbox and
Connectors (621-645), then user row + theme toggle + settings button (647-690). Rows: `BotListItem.svelte:66-125`
(avatar md 40, name `text-sm`, label chip 16 px, time micro, preview, accent unread count).

Changes (impact order):
1. **Bottom of sidebar.** Replace the Inbox/Connectors nav + theme + settings trio with `Connect apps` pill (opens the
   plugins dialog, see 1.12) + account avatar menu (Settings, About, Help, Send feedback, Log out). Theme moves to
   Settings > Appearance (Follow system / Light / Dark). Inbox becomes a filter chip above the list ("Needs you 3")
   so waiting items stay one click away. Files: `BotSidebar.svelte:615-690`.
2. Tiles: Grok shows **4 across**, we show 3 (`--tile: 76px`). Make the tile 68 px and the grid `repeat(4,1fr)` at 300 px.
   `BotTile.svelte`, `tokens.css`.
3. Unread: Grok uses a 8 px **blue dot** at the row's right end (no number) and bolds nothing. Synus accent count
   badge is louder. Keep the number only when > 1, otherwise a dot. `BotListItem.svelte:112-119`.
4. Group rows: preview should lead with the speaker ("Ines: pushed the revised header spec"); stacked avatars (2 + "+N");
   channels get a small "#" badge on the avatar (`ui-mobile-chat-image-stack-header.jpg` phone list shows both).
   Verify in `bots/ChannelListItem.svelte`.
5. Collapsed rail: Grok keeps avatars + "+" + "?"; ours matches (`BotListItem` compact). Add the "?" help entry.
6. Row menu on right-click (Rename, Pin, Move to section, Hide, Mark read/unread, Delete). Synus has a kebab menu only
   (`BotSidebar.svelte:377-407`); add `contextmenu` handler, add double-click-to-rename on the name.
7. Primary bot: Grok marks one bot as "primary" (main contact; right-click "Replace with different Bot"; cannot be a team bot).
   Synus has `bots.default`; show it pinned first with no special badge, and add "Make main bot" to the row menu.

### 1.3 Chat header
Shots: `ui-sidebar-1to1-chat-light-alfred.png` (desktop), `ui-mobile-chat-image-stack-header.jpg` (phone), `ui-bot-to-bot-pair-view-close-chat.png`

Grok: nothing but a **floating pill** centred at the top: 22 px avatar + name 16 px / 500, 42 px tall, radius full,
1 px hairline + soft shadow, content scrolls under it. Right edge: one monitor icon (opens the bot's screen /
right panel). Clicking the pill opens "conversation details" (name, label, picture, Share). Phone: three floating
44 px glass circles/pills: back, avatar+name pill, monitor. No border-bottom bar.

Synus (`chat/ChatView.svelte:573-620`): `h-12` bar with back, avatar + name button + thread title, then project,
"Synus cloud"/node, Key findings toggle, Files, Agents, side-panel toggle.

Changes:
1. Make the header a **floating centred pill** (avatar 22 + name) with a `bg-bg/80 backdrop-blur` strip fade behind
   it; right side = one icon (panel). Anything else moves: Files and Helpers become panel sections (they are tabs
   already); the detail toggle moves into the panel header or a "..." menu; project/node become a quiet line in the
   panel header ("Runs on <server>").
2. Phone: the same three floating controls at 44 px, `safe-area-inset-top` padding, messages scroll under them.
3. Channel header (`channels/ChannelHeader.svelte`): same pill, but stacked avatars + name + "N bots"; Grok has no
   "Answers by default" chip (we keep it but demote it into the members panel header).

### 1.4 Message bubbles and timeline
Shots: `ui-light-sidebar-folders-handoff-lines.jpg`, `ui-sidebar-1to1-chat-light-alfred.png`, `ui-chat-approve-before-change.png`

Grok: bot bubble `#f1f1f1` light, **radius ~16-20**, padding **12 x 10**, 15-16 px text, leading ~1.4, no avatar, no
border; consecutive bubbles stacked with a **6 px gap** (texting style: a reply of 2-3 short paragraphs is 2-3 bubbles);
first bubble of a run has the usual radius (no flat corner). User bubble: black, same padding, radius ~20 so single
lines look like a pill, right-aligned, max ~640 px. Centred timestamps ("Today 1:55 PM", 12 px grey) between groups
after a gap. Inline links blue. Code chips: monospace, red-brown text on a light tint. Reads very quiet: no borders
and no shadows anywhere in the thread.

Synus: `MessageBubble.svelte:110-168` already does this (`splitBubbles`, radius 20, `px-4 py-2.5`, `gap-1.5`, flat top-left
corner on first bubble, centred timestamps at `ChatView.svelte:314`). Differences:
- Padding 16 x 10 vs Grok 12 x 10: tighten to `px-3.5` (14).
- Flat `rounded-tl-md` on the first bubble is not in Grok. Drop it for 1:1 chat; keep it only in groups to tie the name
  label to the bubble.
- "New messages" pill (`ChatView.svelte:709`): Grok shows a **round 40 px arrow-down button** over the composer's top
  right with a thin border (`ui-light-sidebar-folders-handoff-lines.jpg`, arrow at the bottom of the thread) and, when
  messages arrived, a grey text pill "1 new message x". Ours is a black pill; make it the quiet circle.
- Hover actions: see 1.5.
- Bot's reasoning: Grok never shows "Thinking..." copy in the bubble; the sidebar row shows "typing/working".
  Synus `MessageBubble.svelte:111-130` shows a collapsible trace. Keep, but render as a small grey system line
  ("Thought for 12s") not a bubble-level chevron.

### 1.5 Hover actions and reactions
Shot: `ui-voice-memo-bubble-waveform-1x.png`, `ui-dark-broadcast-line-6-agents.png`

Grok: when you hover a message, a cluster of **3 ghost icons** (smiley react, reply arrow, "...") appears **beside** the
bubble, vertically centred, ~28 px each, grey. "..." holds Copy, Mark unread, Delete, Disable drafts etc. Docs say
reactions are lightweight acknowledgements (a reaction is never a safety decision).

Synus: `MessageBubble.svelte:174-206` puts text buttons (Copy, Reply, Retry) **under** the bubble.
Change: move to the side cluster; add an emoji react (6 presets, stored on the message, visible to the bot as
"user reacted") and a "..." menu. Needs a small API (`POST /api/messages/{id}/reactions`). Retry stays visible only on
failed messages.

### 1.6 System lines (handoffs, routines, renames)
Shots: `ui-light-sidebar-folders-handoff-lines.jpg`, `ui-dark-broadcast-line-6-agents.png`, `ui-dark-new-bot-settings-panel.png`

Grok: centred, 13 px, grey (`#777`), no pill, no border: "Message from [avatar 18] Analytics Agent", "Messaged [avatar]
Rankem Engineer", "Created routine [clock] Overnight perk PRs + TestFlight", "2 messages with [two overlapped avatars] 2 Bots",
"Message: [3 avatars] 6 agents" (broadcast), "Renamed to Researche Bot" (when the bot was renamed from chat).
Avatars inline are 18 px, same baseline as text. Vertical rhythm: 18 px above and below. Click opens the pair view (1.7).
They are not collapsed rows with borders.

Synus: `cards/SystemLine.svelte` + `SystemTimelineLine.svelte` (centred, `text-micro text-subtle`, avatars 14 px, hover pill,
expand panel with border at 180). Already the same idea. Changes: bump text to 13 px and avatars to 18 px; add
"Renamed to X", "Message: N bots" (broadcast) and "Joined the group" variants; make click open the pair view, not an inline
bordered card.

### 1.7 Bot-to-bot pair view (missing in Synus)
Shot: `ui-bot-to-bot-pair-view-close-chat.png` (the clearest evidence in all the material)

Grok: from a handoff line you open a **read-only conversation between two bots**. Header pill shows both avatars with a
small "⇄" glyph: "[Sell Bot] ⇄ [Yap Bot]". The thread is a normal bubble thread but every **run of bubbles has a name
label above it in that bot's own colour** (12 px / 500) and a **16-18 px avatar at the left of the last bubble of the
run** (bottom aligned). No composer. A centred grey pill **"Close Chat"** (36 px, radius full) sits where the composer
was. The sidebar still shows the bot you came from selected.

Synus: handoffs show as `From X` bubble in the receiving bot's DM (`MessageBubble.svelte:73-82`) and as system lines; no
pair view.

Change: new `cards/BotPairView.svelte` + route `b/[bot]/with/[other]` (or a sheet on phones); the data is already in the
two DM threads (`author_kind='bot'`, `author_bot_id`). Reuse bubble styles; per-bot colour = `--av-N`. Also use the same
"name label above the run" in group chats (1.9).

### 1.8 Composer
Shots: `ui-sidebar-1to1-chat-light-alfred.png`, `ui-voice-memo-bubble-waveform-1x.png`, `ui-light-sidebar-folders-handoff-lines.jpg`

Grok: one rounded pill, ~44 px tall, radius full, 1 px hairline, **no shadow in thread, a faint one when focused**;
inside left a 28 px round "+" (attach), placeholder "Message <Bot name>" grey, inside right a 20 px outline mic
(dictate); at the far right a **38 px round filled button**: black waveform glyph = *Start voice chat* (only when the
box is empty), turns into an arrow-up send button as soon as there is text. In a bot-coloured session the filled
button and the user bubbles take the bot's colour (setting: Appearance > Accent: Bot color / Black).
Drop zone overlay for files. Send = Enter, newline = Shift+Enter, Cmd+Enter sends from anywhere, Cmd+I focuses.
Docs: "Send another instruction while work is in progress" is allowed; a direct message redirects the current turn.

Synus: `Composer.svelte` (placeholder at 458 - `ChatView.svelte:749` already says "Message <bot>"; the default
"Message Synus" leaks only outside bots), mic = dictate (485), model picker inside the field (598), `ComposerV2.svelte`
exists (305 lines, mic at 281), mid-run messages already supported.

Changes:
1. Move the model picker and other per-message options out of the pill into the "+" menu (keep the pill = + / text / mic / action).
2. Add the **voice-chat button** that appears only when empty and becomes send when text exists (1.10).
3. Setting "Accent your chats with each bot's colour" (user bubble + action button use `--av-N` of the bot). Default Black.
4. Shortcuts: Cmd/Ctrl+I focus, Cmd/Ctrl+Enter send, Cmd/Ctrl+D dictate (see 3.5).

### 1.9 Group chat (channel)
Shots: `ui-channel-members-panel.png`, `ui-dark-broadcast-line-6-agents.png`, `ui-mobile-chat-image-stack-header.jpg` (phone list with group rows)

Grok: In the **To:** field of a New chat you add 2-6 bots as chips, the group gets a generated name (editable),
you describe the shared outcome and who owns the next step. Right panel for a group = **Members**: 28-32 px avatar + name
rows (row 44 px) and a muted "+ Add Member" row, with the gear and "»" at the top right. Header = stacked avatars + name.
Messages from several bots: each run gets the coloured name label + last-bubble avatar (1.7). Handoffs between bots
do **not** appear in the group (they live in each bot's own chat and in the pair view) unless told to reply in the group.
Approvals, login/secret requests and email/Slack drafts do **not** appear in a group; answers to questions/forms go
back to the bot that asked.

Synus: `routes/(app)/chat/channel/[id]/+page.svelte` - avatar 16 + name above **every** answer (314-318), members toggle
button (264-272), side panel `ChannelMembers.svelte` (a desktop aside at 344-348, sheet on phones), empty state with
@name / @everyone / Reply help (288-302), placeholder explains lead (338).

Changes:
1. Replace the per-answer name row with the run-grouped label + avatar-on-last-bubble layout (shared with the pair view).
2. **"Who is answering" row** above the composer: small avatars of the bots currently working ("Quill and Atlas are working"), since several bots reply in parallel.
3. Members panel: show per-bot status dot and "owns: <label>" chip; keep lead but demote it to a star menu item.
4. Creation flow: a "To:" chip field (type a name, Enter) instead of a form modal (`channels/NewChannelModal.svelte`), name generated from member names, with Cmd/Ctrl+Shift+N.
5. Broadcast line "Message: [avatars] 6 bots" when you use @everyone.
6. Group row in the sidebar/phone list: stacked avatars, speaker-led preview (1.2.4).

### 1.10 Voice
Shots: `ui-voice-memo-bubble-waveform-1x.png`, `ui-phone-call-card-transcript.png`, `ui-meeting-bot-tile.png`; text in `.scratch/grok/new/giving-grok-bot-a-voice.txt` and docs `chat-and-collaboration.txt`

Grok has three separate things: **dictation** (mic in the field, edit then send), **voice memo** (bot replies with an
audio bubble) and **voice chat** (a live call, 1:1 only, not in groups).
- Voice memo bubble: grey bubble, 44 px top row = 32 px play button + "1x" speed chip (a joined pill, #e6e6e6), a
  **48-bar waveform** (2 px bars, 1 px gap, grey, played part darker), duration right ("2:18"), a collapse chevron;
  below, the **transcript** in 15 px grey that fades at the cut-off, expandable.
- Call card in the thread after hang-up: header "[phone] Internet Provider - 00:38", then the same player row, then
  the transcript as two-sided bubbles (their side grey, bot side filled with the bot colour, radius 20), and a
  status footer ("<Bot> is wrapping up", with a shimmering text).
- Live call: "Connecting..." / "Calling...", then a floating widget: avatar, waveform dots, Mute, Show transcript,
  Show settings (voice, speed, language, auto-detect), red Hang up; sidebar shows "Voice chat in progress"; only one call at a time
  ("End the current voice chat?"); errors: "Voice chat failed" + reason + Dismiss.
- In meetings the bot is a labelled tile ("<Bot> (Name's Bot)") with its own colour disc.

Synus: dictation only (`composer/MicButton.svelte`, `recorder.ts`, `api.transcribe`). No audio replies, no call.
Change list (larger work): (a) audio-reply bubble component `cards/VoiceMemo.svelte` (needs TTS on the hub),
(b) call widget + `Start voice chat` button (WebRTC or STT+TTS loop), (c) call card with transcript. Do (a) first.

### 1.11 Choice, approval, plan and work cards
Shots: `ui-choice-card-ABCD.png`, `ui-chat-approve-before-change.png`, `ui-plan-card-steps-checklist.png`, `ui-light-settings-panel-description.jpg` (collapsed pick + Running work card), `art-board-card-high-normal-low.png`

Choice card (Grok): white "island" card, radius ~14, padding 18, soft shadow (it floats, in chat it is flat grey),
question 16 px / 600, then option rows 36 px tall with **square 24 px letter keys** (A B C D; key has `#efefef`
fill, radius 8, 12 px grey letter) and 15 px label; no row borders, hover = light grey wash. A close x at top right.
After picking, the card collapses to a grey row: letter key, chosen text greyed, a check at the right end, inside a bubble-width
card; the question stays above it as the grey title line.
Synus `cards/ChoiceCard.svelte` already has letters, collapse-to-pick, Undo, free-text row, danger tone (very complete).
Small changes: drop the 1 px border in chat context (`ChoiceCard.svelte:210`), key = 24 px rounded square (`.key`), move the check to the
right and Undo to a hover link.

Plan card (`ui-plan-card-steps-checklist.png`, missing in Synus as an in-chat card): title "Optimization plan" 20 px / 600; steps 1-5 with a
**circled number (22 px) and a 1 px vertical connector line**, step title 16 px / 600 including its time box in
parentheses, one grey line of why below; then a divider-less **checklist** (18 px square checkbox, 15 px label,
priority word right-aligned grey: critical / high / medium / enabler). Build `cards/PlanCard.svelte` from the
mission plan (`MissionBar.svelte`, `PlanLanes.svelte`).

Work card (Grok): looks like a bubble: title 15 px / 500 left, status pill right (blue "Running" with a 12 px spinner;
green "Done"), one outlined button below ("Open in Cursor", "View PR" black). No border, no progress bar.
Synus `cards/WorkCard.svelte:192-290` has border + progress bar + metadata; keep the data but use
`bg-bubble-bot`, no border, and show the bar only when determinate.

Approve-before-change tone (`ui-chat-approve-before-change.png`): the bot ends with "Nothing changes until you approve. Want me to ...?"
and the user answers in plain text; no modal. Match that: approvals for write actions should be an in-chat choice card, not a toast or page.

### 1.12 Right panel
Shots: `ui-light-account-menu-and-screen-panel.jpg` (screen + Routines), `ui-light-routine-editor.jpg`, `ui-light-settings-panel-description.jpg`, `ui-dark-new-bot-settings-panel.png`, `ui-channel-members-panel.png`

Grok: ONE panel (384 px, no tabs): top row = gear icon and ">>" collapse at the right; a **16:10 thumbnail of the bot's
screen** (radius 10, 1 px border), caption "<Bot>'s screen"; **Routines** section header (13 px grey) with "+" at the right;
routine rows = 18 px green clock icon, name 15 px, schedule line 13 px grey ("Weekdays at 9:00 AM"). Empty state: one grey
sentence and a "Create Routine" outline button. Click a routine = in-panel **Routine editor**: header "< Routine >>",
row with Active switch, Delete (ghost) and **Test run (black)**; Name (input 40 px), Instruction (textarea ~140 px),
"When to run" card with clock row and "+ Add another", **Run history** list (date/time left, green check right).
Gear = **Settings** drill-in: large 64 px avatar centred, Name, Title (optional), Description (textarea), a Notifications
card with description and switch, bottom "Share as template" (docs now put name/label/picture into conversation details
and drop the description for personal bots).

Synus: `chat/ChatView.svelte:334-340` gives seven tabs (Threads, Helpers, Files, Routines, Board, Work log, Settings);
`shell/RightPanel.svelte` supports tabs or a drill-in `back` header already. `routines/RoutineEditor.svelte` (467 lines)
and `RoutinesTab.svelte` match Grok in content.

Change: default view = **Overview** (no tab bar): [computer card: server status + "Open screen" when we have it],
Routines list, Helpers (count, expand), Files (count, expand), Board link; gear = Settings drill-in; header "..." =
Threads and Work log as drill-ins. Keep tabs only inside drill-ins. Files: `ChatView.svelte:334-340`, `RightPanel.svelte`,
`shell/RoutinesTab.svelte`. Add "Test run" and a run-history list in the editor if not present (`RoutineEditor.svelte`).

### 1.13 New bot flow and settings dialog
Shots: `ui-dark-new-bot-settings-panel.png`, `ui-plus-menu-new-bot-new-channel.png`

Grok: "+" > New Bot > dialog with **Name**, a shape picker and a colour picker, **Create**; it opens the chat and you give the
bot its job in the first message (docs: "give it its job, sources, approval boundaries, and ask it to remember
them"). Everything else is edited later by telling the bot. Conversation details (click the name pill): picture tabs
**Bot** (character) / **Generate** / **Upload**, editable name, editable label ("Add a label").
Synus: `bots/NewBotDialog.svelte` (Name, Label, Look, Instructions up to 8000) and `templates/NewBotInterview.svelte`.
Keep, but make the first screen minimal (Name + Look + Create) with "More options" for label and instructions, and
let the first chat message define the job; add Cmd/Ctrl+N. Add Generate/Upload tabs to `bots/settings/LookPicker.svelte`.
Also from chat: a bot can be "Renamed to ..." (system line).

### 1.14 Plugins / Connect apps dialog
Shot: `ui-dark-plugins-dialog.png`

Grok: modal ~1370 px wide in a 2000 px window (about 68%), radius 18, title "Plugins" 22 px / 600, close x. Segmented
**Marketplace | Yours**, a filter icon and a search field (300 px, radius 10) right-aligned. Results as **2 columns** of rows
(row 90 px): 40 px rounded-square logo, name 17 px / 600 (+ a small "Team" chip), one-line description truncated grey,
at the right a text button **Add** or a green "check Added". Scrolls inside the dialog.
Synus: connectors live on a settings page `routes/(app)/settings/connectors`. Change: open the same catalogue as a
modal from "Connect apps", two columns, Marketplace / Yours, Add / Added. The 210-connector catalogue already exists.

### 1.15 Templates and sharing
Shots: `ui-template-publish-sheet.jpg`, `old-templates-team.jpg`

Grok: "Share" in conversation details > "Create a copy" > an **Unpublished template card in the chat** (avatar, name,
2-line description, Publish (black) + View Details (outline)); details sheet lists integrations as rows (36 px logo,
name, 1-2 lines) and a bottom bar with the audience selector (globe icon "Public link v", or Team) and Publish. After
publishing: Copy link, Update template, Delete Template. Recipient: preview page, "Add to Grok Bot" / "Import Bot".
Synus has all steps (`templates/ShareTemplate*.svelte`, `TemplateInstallFlow.svelte`, `TemplateGallery.svelte`).
Change: only the in-chat template card (post the card as a bot message) if it is not already.

### 1.16 Board / tasks
Shots: `art-board-card-high-normal-low.png`, `art-notion-tasks-board.png`

Grok art shows a board with tabs **Board | List | Timeline**, a title ("Feedback triage") and a time word at the right
("Overnight"), assignee initials bubbles (24 px, tinted) at the top right, columns with a coloured dot + name + count and a
grey column background (radius 14), cards = white, radius 10, title 15 px / 500 + subtitle "Bug, from support" 13 px grey,
"+ Add" ghost row. Bots keep the board outside the chat (their own tool); the user sees it as a card or link.
Synus: `components/board/*` (Board, BoardCard, BoardTab, BriefCard). Change: add the List view and the "kind, source"
subtitle line on cards; show a compact board preview card in chat.

### 1.17 Mobile
Shots: `ui-mobile-chat-image-stack-header.jpg`, `ui-light-sidebar-folders-handoff-lines.jpg`

List = same rows (avatar 40, green online dot at the avatar's bottom right, label chip, time). Chat = floating
header controls (1.3), images from the bot's computer as a **fanned stack** with a "1/3" counter chip, links blue,
voice-first composer (waveform button). Docs: Cmd+K palette and shortcuts are desktop only; phones use "+" > New Group Chat.
Synus: responsive sheet panel and 44 px touch targets are already done (git log). Change: floating header and image
stack (`ImageThumb.svelte`, `MessageBubble` attachments).

### 1.18 Settings dialog
Docs `settings-and-notifications.txt`: dialog panes **General | Computer | Vault | Usage & billing | Updates**. General =
Account, Appearance (Follow system / Light / Dark; **Accent: Bot color / Black**; Language 20+; spell-check),
System (microphone, hardware acceleration), Bot (Timezone for routines; Auto-review switch and custom rules), Import
(memory import from another assistant). Apps are NOT in settings (they live behind "Connect apps").
Synus has `routes/(app)/settings/{account,advanced,connectors,env,models,permissions,security,servers,vault}` + a settings dialog
(`openSettings`). Change: add Appearance with Accent + Timezone to the dialog; add "Import memory" (a prompt to paste into
another assistant, then paste the answer back) as a shared-memory feature.

---

## 2. How Grok bots work together

Facts from docs.x.ai `chat-and-collaboration`, `bots`, `how-grok-bot-works`, `team-bots`, `settings-and-notifications`,
learncursor.dev, ando.so, metagrok.

**Objects.** A *bot* (durable teammate: name, label, picture, own memory, own chat) and a *group chat*. There is no
separate "channel" object in the docs (the app menu in older builds said "New Channel"; docs and phones say group chat).
Per account: up to **50 bots and groups combined**; a group takes **2 to 6** bots. A **primary bot** is the user's main
contact: it checks in by itself and coordinates the others. A *team bot* is shared (owner / manager / collaborator, see
`diagram-team-bot-roles.png`), cannot be primary, and cannot be mixed into a group with the user's own personal bots.

**Creating a group.** New chat (Cmd/Ctrl+Shift+N, palette "New group chat", or + > New Group Chat on phones) > "To:" 2-6
bots > open the group > edit the generated name (right-click > Rename chat, or the pill > details) > write the shared
outcome and who owns the next step. Membership can be edited later. The group's purpose is changed by telling the bots.

**Who answers.**
- Plain message: the participating bots decide who responds (no lead).
- `@Bot`: only that bot. Several `@` mentions: each of them. `@everyone`: all, "sparingly".
- **Reply** on a bot's message: your answer goes to that bot.
- Good kickoff = one owner per stage ("@Researcher gather... @Writer draft... @Reviewer check, do not publish"). Parallel
  handoffs create duplicate work and noise; say who owns the next step.
- Every bot reply (also in a group, also bot-to-bot) counts against usage: fewer bots = fewer replies.

**Handoffs.**
- A bot sends an **asynchronous message** to another bot; the receiver wakes, works, and may reply later.
- It shows up in the **sender's chat as a system line** ("Messaged X"), in the receiver's chat as "Message from Y", and in the
  pair view. It does **not** appear in the group; the bots' messages land in their own chats. To keep replies in the group,
  tell the bot ("Reply here in the group. Don't message me privately") or have it remember that rule.
- Group handoff messages are **text only**; send an image directly bot-to-bot when the other bot must look at it.
- A handoff needs a person the bot acts for in that turn: personal bot in the app or own Slack DM = yes (reply lands in the app);
  personal bot in a Slack channel thread = no (shared thread); team bot in Slack = yes, to the mentioner's own bots.
- There is **no switch** to stop bots messaging each other; you tell them ("Don't message other bots. Ask me first."), then have each
  remember it, or open the bot's chat and tell it to stop.

**What does not appear in a group.** Approval requests, login/secret requests and email/Slack drafts (they go to the bot's own
chat, owner only). Your messages can carry attachments; a bot's group reply can carry files, questions and forms, and your answer
goes to the bot that asked. No voice call in groups.

**Ownership and identity.** Every bot has a named human owner; only the owner renames or changes the picture. Every bot on one account
shares the **same computer, files, browser sessions and logins** ("do not use separate bots as a security boundary"). Facts like your
name and time zone are shared across your bots; everything else is per bot.

**Memory in groups.** Each bot keeps its own memory; your bot can use what you told it privately; everything it *says* in the group
is visible to the others. Tell your bot what to keep out.

**Notifications and attention.** Per-bot notification switch (finishes or needs you). **Groups do not have the switch**; the
sidebar shows needs-attention / unread / working for groups. Hide (not delete) to quiet a helper bot. Delete erases memory,
routines, attachments, shared facts and the template link.

**Where messages appear (summary).**

| Message | Appears in |
|---|---|
| You write in the group | the group; bots answer there |
| Bot to you privately | that bot's own chat |
| Bot to bot | sender's chat (line), receiver's chat (line), pair view; not the group |
| Approval, secret, login, draft | the bot's own chat |
| Routine result | the bot's chat (quiet by default; exceptions ping) |

### What Synus lacks (verified against `docs/specs/PHASE3-BOT-MESSAGING.md` and the channel page)

| Grok behaviour | Synus | Gap |
|---|---|---|
| Bots decide who answers | Lead bot answers unless `@` (channel page 338, `channelsApi.setLead`) | Intentional; add a visible "who is working" row, and let a bot say "handing this to @X" as a system line. |
| Pair view of a bot-to-bot thread | none | Build (1.7). |
| Handoffs stay out of the group, shown as lines | `SystemTimelineLine` lines in group; guard lines | Decide per message: keep in group by default? Grok does not. Add `visibility: group|private` and a "Reply here in the group" toggle. |
| "To:" chip creation, 2-6 bots, generated name | modal form, cap 6 (`CHANNEL_CAP`) | Rebuild the flow (1.9.4); add a combined bots+groups cap (50). |
| Approvals not shown in groups | not verified | Route approval/secret/draft cards to the owner bot's DM from a channel, with a line "Asked you in <bot>". |
| Primary bot | `bots.default` | Add "Make main bot", daily check-in routine seeded for it. |
| Reply-to-bot | `Reply` exists (`MessageBubble.svelte:185`) | Keep; make it a hover icon. |
| Reactions | none | Add (1.5). |
| Team bot roles (owner, manager, collaborator) | none | Later: needed only when Synus has teams. |
| Loop limits | **Ahead of Grok:** hop <= 4, pair rate, hourly budget with a visible guard line | Keep. Mention in docs as a feature. |
| Per-bot colour name labels in a group | avatar + name above every answer | Change (1.9.1). |
| Voice (dictate, memo, call) | dictate only | Build memo first, then call. |
| Import memory from another assistant | none | Cheap: a prompt + paste box that feeds the main bot. |

---

## 3. Concrete change list, ordered by visual impact

| # | Change | Where (files) | Size |
|---|---|---|---|
| 1 | Floating centred header pill; one panel icon; move Files/Helpers/detail toggle/project/node into the panel or "..." | `chat/ChatView.svelte:573-620`, `channels/ChannelHeader.svelte`, `app.css` (new `.hdr-pill`) | M |
| 2 | Right panel: single Overview (computer card, routines, helpers, files) with gear to Settings and drill-ins; drop the 7-tab bar | `chat/ChatView.svelte:334-340`, `shell/RightPanel.svelte`, `shell/RoutinesTab.svelte`, `routines/RoutineEditor.svelte` (Test run + run history) | M |
| 3 | Bot-to-bot pair view with "Close Chat" and coloured name labels | new `cards/BotPairView.svelte`, route `routes/(app)/b/[bot]/with/[other]`, `cards/SystemLine.svelte`, `cards/SystemTimelineLine.svelte`, `MessageBubble.svelte:73-82` | M |
| 4 | Group thread layout: run-grouped coloured name label, avatar on last bubble, "who is working" row, broadcast line | `routes/(app)/chat/channel/[id]/+page.svelte:304-322`, `MessageBubble.svelte` | M |
| 5 | Sidebar bottom: `Connect apps` pill + account menu; theme/Inbox out | `shell/BotSidebar.svelte:615-690` | S |
| 6 | Hover action cluster beside the bubble (react, reply, ...) + reactions API | `MessageBubble.svelte:174-206`, hub messages API | M |
| 7 | Composer: pill = + / text / mic / action; waveform "voice chat" button when empty; per-bot accent setting | `Composer.svelte:458-485, 598`, `composer/ComposerV2.svelte`, `settings` Appearance | M |
| 8 | Voice memo bubble (play, 1x, waveform, transcript) and, later, call widget + call card | new `cards/VoiceMemo.svelte`, `composer/MicButton.svelte`, hub TTS | L |
| 9 | Plugins dialog (Marketplace / Yours, 2 columns, Add / Added) from "Connect apps" | `routes/(app)/settings/connectors`, new `connectors/PluginsDialog.svelte` | M |
| 10 | In-chat Plan card (numbered steps with connector, checklist with priority words) | new `cards/PlanCard.svelte`, `MissionBar.svelte`, `PlanLanes.svelte` | M |
| 11 | Group creation as a "To:" chip field with generated name + Cmd/Ctrl+Shift+N | `channels/NewChannelModal.svelte`, `shell/BotSidebar.svelte:326-352` | S |
| 12 | Quiet cards: Work card and Choice card without borders, bubble background, check at right | `cards/WorkCard.svelte:192-290`, `cards/ChoiceCard.svelte:210` | S |
| 13 | Keyboard: Cmd/Ctrl+K palette (bots, groups, messages, files, routines, actions), +Shift+F, +N, +Shift+N, +1..9, Alt+Up/Down, +B, +/ | `routes/(app)/+layout.svelte:50` (today only Ctrl+K = new thread) | M |
| 14 | Sidebar polish: 4-across tiles, blue unread dot, right-click menu, double-click rename, primary-bot "Make main bot", speaker-led group previews | `bots/BotTile.svelte`, `bots/BotListItem.svelte:112-119`, `shell/BotSidebar.svelte:377-407`, `bots/ChannelListItem.svelte` | S |
| 15 | Bubble tuning (padding 14 x 10, no flat corner in 1:1, 640 px max, dark-mode user bubble not white, quiet "new message" arrow circle) | `MessageBubble.svelte:85, 163`, `chat/ChatView.svelte:709`, `tokens.css:57` | S |
| 16 | New-bot minimal path (Name + Look + Create), Generate/Upload avatar tabs, "Renamed to" line | `bots/NewBotDialog.svelte`, `bots/settings/LookPicker.svelte` | S |
| 17 | System line text 13 px, avatars 18 px, new variants (renamed, broadcast, joined) | `cards/SystemLine.svelte:77-186`, `routines/RoutineSystemLine.svelte` | S |
| 18 | Mobile: floating glass header controls, fanned image stack with counter | `ChatView.svelte`, `ImageThumb.svelte` | S |
| 19 | Settings: Appearance (theme, accent), Timezone, Import memory | settings dialog (`$lib/state/settings.svelte`) | S |
| 20 | Board List view + subtitle "kind, source" + chat preview card | `board/Board.svelte`, `board/BoardCard.svelte` | S |

## 4. Microcopy style (describe, do not copy)

- Short, first person, calm. The bot says what it did in one sentence, then what it will not do without a yes ("Nothing
  changes until you approve") and ends with one small question.
- Choice cards: a plain question as the title, one reassurance line as subtitle (no action happens before you pick).
- Labels are two words or less: Active, Delete, Test run, Add another, Share, Publish, Close Chat.
- Status words carry the meaning (Running, Done, Needs approval); colour only backs them up.
- Empty states are one grey sentence plus one outline button. No illustrations.
- Names are friendly and functional ("<Job> Bot"); the label is a role in 1-3 words.
- Time words in lists: clock time today, "Yesterday", weekday, then date (Synus `rowTime` already does this).

## 5. Do not copy

Their avatars (blobs with two white eye strokes), the bot names used in the guides, their marketing art, their copy.
Synus already uses 8 eyeless shapes in 10 colours (`bots/BotAvatar.svelte:28-41`, `tokens.css --av-1..10`); if more personality is wanted,
add an optional centred glyph or a short initial, not eyes.
