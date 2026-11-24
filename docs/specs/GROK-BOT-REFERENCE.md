# Grok Bot reference — what Synus should match

Source: every page under https://x.ai/bot/guides (19 guides), plus https://x.ai/bot,
https://x.ai/bot/marketplace and https://x.ai/bot/use-cases, read on 2026-11-24. This includes
~50 product screenshots and frames from 6 videos (the launch film, the "multiple teams" walkthrough,
and 4 design prototypes). Everything below is described in our own words. Nothing here is copied
art or text, so don't lift their assets; build our own look in the same spirit.

---

## 1. The product in one paragraph

Grok Bot is a team of **long-lived, named AI bots**. Each bot is like a coworker in a DM. It has
a job description, its own memory, the apps it is signed into, its **own always-on cloud computer**
(desktop, browser, terminal), **routines** (schedule or event triggers), recorded **skills**, and
**handoffs** (it can message or trigger other bots directly). You talk to bots in the app (desktop,
iOS), in Slack/Teams, by voice, or by inviting them to a meeting. Bots draft and stage the work,
and you approve anything that leaves the building. Bots can be shared as **templates**, and there
is a public **marketplace**.

"Each sidebar item is not a chat window, it's a long-lived agent." (mobile guide)

---

## 2. Core objects

| Object | What it holds | Notes |
|---|---|---|
| **Bot** | Name, Label/Title (optional short role, shown as a chip), Description (= instructions), avatar (shape + colour), notifications toggle, memory, skills, plugins, routines, its computer | Created from chat ("New Bot" asks "What's the main thing you want…?") or edited in Settings. Starts from a voice note in many guides. |
| **Computer** | A persistent cloud VM per bot: browser, terminal, files, apps, saved logins | The right panel shows a live thumbnail ("<Bot>'s screen"). You can click in to take over (CAPTCHA, 2FA). Logins are shared across all your bots. |
| **Routine** | Name, Instruction (prompt), "When to run" (one or more schedules, "+ Add another"), or an event trigger; Active toggle, **Test run**, Delete, **Run history** with ✓ per run | Bots create routines themselves from chat ("Created routine ⏱ Hourly E2E SLA alerts" shows as an inline system line). New routines are often created **Disabled until you hit Enable**. Most runs are silent by design ("stay quiet on noop"). |
| **Skill** | A recorded playbook: you press **"Teach a task"** and do it once on the bot's computer, and it keeps the click path. Or it's written from chat. | Corrections given twice turn into a rule or skill. |
| **Plugin / connector** | MCP servers + skills: Gmail, Calendar, Drive, Slack, Notion, GitHub, Linear, Clay, Granola… Several accounts per service. | "Plugins" dialog: Marketplace / Yours tabs, search, categories (Featured, Agent Orchestration…), Added ✓ / Add. |
| **Channel** | A group chat: a roster of bots + you ("Members", "+ Add Member") | One channel per project. The author caps it at 6 bots. Bots talk to each other in it. |
| **Folder / section** | Sidebar grouping of bots (e.g. Cursor, Ops, Content, mobile, Projects, Unassigned, Hidden Bots) | Collapsible, with counts. Colour-coded in the Founder pack. |
| **Template** | A bot packaged as a "recipe": instructions + non-personal memories + first-party plugins/skills. **No secrets, no custom code, no computer, no chat history.** | Share as template → Unpublished card in chat → View Details (Context = instructions and memories; Integrations) → Publish to **Team** or **Public link** → Copy link → "Add to Grok Bot" page → review → **Add Bot**. |
| **Setup pack** | Several bots + folders + paused routines + a shared data folder + onboarding questions | E.g. "Founder Mode": 1 chief of staff, 8 bots, 4 folders, 16 paused routines, ~20 onboarding questions. |

---

## 3. UI — desktop layout (from screenshots)

Light theme in most shots (a dark theme exists too: the Plugins dialog is shown dark), off-white surfaces, near-black text, rounded corners everywhere (~12–16 px),
soft grey bubbles, very little chrome. Mac-style window. Three columns:

### 3a. Left sidebar (~25% width)
- Top: **"+"** button, which opens a menu: **New Bot** / **New Channel**. There's also a sidebar-collapse icon.
- **Search** field.
- **Pinned bots** row: large avatar tiles (about 3–4 across) with the name and the label chip under them. The selected tile gets a grey rounded background.
- **Folders** (section headers in small grey text, collapsible, with item counts): each row has the avatar
  (40 px), **name**, optional **label chip** (e.g. "Engineering", "Bug fixer", "Infra", "Data"),
  **time** (or "Yesterday", "Monday") on the right, and a one-line **last message preview**. An unread
  **blue dot** and a green "online/working" dot sit on the avatar.
- Channels show **stacked avatars** of their members.
- "**Unassigned**" and "**Hidden Bots**" sections with counts. There's a "↓ More unreads" floating pill.
- Bottom: **Plugins** entry, then the **user row** (avatar + name). Clicking it opens a menu: Get … for iOS,
  Settings, About, Help Center, Send Feedback, Log out.
- Collapsed mode: an icon rail of avatars only, plus "+" and "?".

### 3b. Center: chat with one bot (or channel)
- Header: small avatar + bot name. A monitor icon on the right toggles the computer panel.
- Bot messages: grey rounded bubbles with no avatar on each message. User messages: **black pill bubbles**, right-aligned.
  Short consecutive bot messages are split into several bubbles (texting style, not long essays).
- Centered **timestamps** ("Today 1:55 PM", "Tuesday 11:13 PM").
- **Inline system lines** (small, centered, grey): "Message from 🟠 Analytics Agent", "Messaged 🟤 Rankem
  Engineer", "Created routine ⏱ Overnight perk PRs + TestFlight", "2 messages with 🟠🟤 2 Bots".
  These lines are how bot-to-bot handoffs show up in your chat, and you can expand them.
- **Choice cards** (bot asks a question): title ("Want me to send that to Lilet?"), subtitle ("I won't send
  anything until you pick."), lettered options **A / B / C** as rows, ✕ to dismiss. After you pick, it collapses to
  the chosen option with a ✓. The same card is used for approvals: "Approve these write actions? A Approve
  recommended / B Hold".
- **Work cards** for long-running delegated jobs: title, status pill ("⟳ Running" in blue, "● Done" in green),
  branch/PR line, "± 11 files changed +439 −17", buttons **View PR** (black) / **Open in …** (outline).
- Inline **screenshots** from the bot's computer, image stacks with a "1/3" counter, links in blue.
- Hovering a message shows actions: emoji react, reply, more (…).
- "↓ 1 new message ✕" floating pill.
- Composer: rounded pill, "+" on the left, placeholder "**Message <Bot name>**", and a black round **mic** button
  on the right (voice is first-class).

### 3c. Right panel (collapsible, `»` to hide, ⚙ to open settings)
- **"<Bot>'s screen"**: a live thumbnail of the bot's computer. Click it to open the full remote desktop,
  which has a **"Teach a task"** record button in its title bar.
- **Routines** list with "+": a green clock icon, the routine name, and a human schedule ("Every Friday at 10:00 AM",
  "Weekdays at 9:00 AM", "Every day at 9:15 AM, 1:15 PM, and 5:15 PM").
- Clicking a routine opens the **Routine editor** in the same panel: ‹ back, title "Routine", **Active toggle**,
  **Delete**, **Test run** (black), Name, Instruction (textarea), **When to run** (rows + "Add another"),
  **Run history** (date/time rows, each with a green ✓).
- **Settings** view in the same panel: big avatar, **Name**, **Label (optional)** / Title, **Description**
  (the instructions, a long textarea), a **Notifications** toggle ("Get notified when this Bot finishes or needs
  input"), **Share as template** button at the bottom, and "Last updated …".
- **Channel** right panel: **Members** list (avatar + name) + "Add Member".

### 3d. Mobile (iOS)
- The same list, grouped by folder, with label chips and a green online dot.
- Chat header: a floating back button, an avatar+name pill, and a monitor button on the right (opens the bot's screen).
- Work cards (View PR / Open in …) and images render in the chat. Voice mode is used heavily ("like calling a coworker").
- A floating voice/call widget (from the launch video): bot avatar + waveform dots + settings / chat / mic / red end-call buttons, with a live transcript under it.

### 3e. Avatars and identity
- Flat, single-colour **blob characters with two small white "eye" strokes**: circle, cloud, droplet, rounded
  triangle, rounded square/squircle, hexagon, heart, pill. About 8 colours (black, grey, red, orange, amber,
  green, teal, blue, purple, pink, brown). Users can also upload an emoji-style picture.
- Bots have personalities and names (Gus, Jenny, Iris, Quill, "mr. marketplace"), and a joke when you're overwhelmed is a feature.
- Ambient-presence experiments: bot living in the Mac notch, peeking from the screen corner, following the cursor.
  A floating mini chat window over other apps ("Ask about Figma").

---

## 4. How people actually use it (patterns repeated across guides)

1. **One job per bot.** Specialists beat one generalist, because of referenceability, parallelism and scoped memory.
   "Write the bot like a job description: what it owns, its KPI, and where it has to stop and ask you."
2. **One front door.** A Chief of Staff / Bot Boss / Project Manager / Orchestrator is the only bot the user talks
   to daily. The other bots report to it, and it merges their routines into one daily list. Add it once handoffs start to hurt, not before.
3. **Bots hand off directly.** For example: Analytics → Creatives → Engineer, or Insights + Social → Outreach → Sell. Context moves
   with the work, so the user isn't the glue.
4. **Draft, then human send.** Bots research, draft and stage. Nothing is sent, posted, merged, spent or written to a
   system of record without an explicit yes. Read paths are kept separate from write paths, and permissions start small.
5. **Quiet by default.** Most routine runs produce nothing. A bot pings only on exceptions (spend doubled, $0 spend,
   a conversion tag died, a P0 email).
6. **Learn on the job.** "Read my sent mail / Slack and write a style guide" is called the highest-leverage
   instruction. Corrections given twice become a saved rule or skill. A weekly **self-improvement scan** (which routines
   fired and got ignored, what I asked for by hand 3 times) proposes fixes for a yes/no.
7. **Ops bot for the bots.** "Jenny" holds a daily 1:1 with each bot to restate the playbook, runs postmortems when a
   bot errs, updates the playbook, announces changes, and onboards new bots.
8. **Board beyond the context limit.** Bots keep a shared board (Projects + Tasks, with columns Todo / In progress /
   Blocked / Done, or Planning / In progress / Paused / Backlog). Every 30 min they review each row (CI, review
   comments, conflicts), move cards, and ping the user on Blocked. A PM bot sets up a project = board row +
   sidebar channel + roster (it reuses existing bots first, proposes ≤5, and creates a new bot only after a yes).
9. **Outer loop / inner loop.** A bot gathers context and writes a clean prompt, then hands it to a coding agent and
   watches the run (transcript, screenshots). It steers the run or interrupts it, demands proof (before/after screenshots), and
   opens a PR. "P0" starts a temporary 5-minute watch routine.
10. **Nightly audits.** 3 a.m. routines for code cleanup, security, i18n, parity, catch-up summaries, plus "You have six hours
    tonight, build whatever you want."
11. **The computer covers apps with no API.** Logged-in sites, vendor portals, ad managers, LinkedIn, and a recorded click path
    when the API is blocked.
12. **Bots work where people are.** Slack threads (people and bots together, @mentions between bots), meetings (the bot
    joins Meet/Zoom, speaks up in chat, follows up), Docs comments (you comment, the bot revises).
13. **Gatekeeper bot.** "Fuse" stops other bots from hammering an ad account or API. Put a gatekeeper in front of anything
    that touches a live API before scaling up.

---

## 5. Safety model

- Rules written in **plain language** (Settings → General → Agent), with **allow and block lists**.
- A **separate review agent** ("Auto Review") checks proposed actions and allows, blocks, or escalates to you.
- Work happens in an isolated VM. Sign-ins are shared across bots ("if you log into a site with one bot, every other
  bot can reach that site too").
- The user takes over the desktop for CAPTCHA/2FA. Passwords and API keys go through a **secure form**.
- Enterprise: SSO, privacy mode, encryption at rest, training opt-out, DLP/cert/proxy/network controls at boot.
- Templates never carry secrets. Users are told to review the details before installing.

---

## 6. Catalogue (for our starter templates)

**Use cases page (56, 9 categories):** General (Chief of Staff, Daily Briefing Writer, Executive Assistant, Inbox
Manager, Presentation Designer, Status Report Writer), Sales (10, e.g. Sales Outbound, Meeting Prep Buddy, Pipeline
Analyst, Renewal Desk), Marketing (13, e.g. Paid Media, SEO/AEO Auditor, Social Media Manager, Newsletter Writer),
Support (Account Health, Ticket Triage…), Recruiting (Talent Scout, Hiring Screener, Calendar Coordinator, Onboarding),
Ops & Finance (Expense Manager, Invoice Coordinator, Contract Desk, Vendor Portal Operator, Security Questionnaire),
Product (Docs Auditor, Feature Request Tracker, Beta Adoption Watcher…), Engineering (Bug Reproduction, Product
Performance, Cloud Agent Orchestrator, Playtest Operator, Prototype Builder), Life (Apartment Scout, Travel
Coordinator, Subscription Cleaner, Personal Site Builder).

**Marketplace:** Featured, From the team, plus Engineering / Sales / Marketing / Design / Personal / Recruiting / Product /
Operations rows of cards (name, author, 2-line description that always states the "never sends without you" limit, **Add**).
There's also an org-design bot ("Alfred") that audits your bot roster for duplicates and missing owners.

**Onboarding:** starter-bot cards (avatar + name + 2-line description) such as Chief of Staff, Inbox Triage, Commitment
Tracker, CRM Scribe, Application Screener, Invoice Chaser, Competitor Watch, Standup Scribe, Data Entry Clerk, Weekly
Recap, List Enricher, Feedback Miner. It also asks which tools you use so your first bot comes with the right connectors.

**Pricing (for context):** $30 / $100 / $200 per month tiers with weekly usage included. Not relevant now (Synus is free).

---

## 7. Synus today vs this target

| Grok Bot | Synus now | Gap |
|---|---|---|
| Many named bots, each with its own instructions, memory, plugins, routines | One agent per user (name + avatar) + short-lived helpers per chat | **Biggest gap.** We need a `bot` object; chats belong to a bot. |
| Sidebar = bots in folders, pinned tiles, label chips, previews, unread dots | Sidebar = chats + admin pages (Servers, Fleet, Activity, Memory, Scheduled, Admin) | Rebuild the sidebar around bots; move admin pages into Settings. |
| Right panel: bot's live screen + routines + settings | Separate pages; PreviewPanel for HTML only | A right panel per bot. |
| Bot computer, live view, take over, Teach a task | Servers (VPS) run the agent; browser vault login cards; no live screen view | Live browser screenshot/stream + takeover + click-path recording. |
| Routines: per bot, created from chat, Active/Test run/Run history, event triggers | Scheduled jobs (cron) per server | Attach to a bot; add Test run, run history, "created disabled", event triggers (email, Slack, GitHub, webhook). |
| Bot → bot messages, channels with a roster, inline "Messaged X" lines | Helpers inside one run; team notes; cross-server delegation | A real bot-to-bot message bus, channels, and the inline system lines. |
| Choice cards A/B/C, approval cards, work cards with status | ApprovalCard, clarify, SubAgentCard, FindingsCard | Mostly there. Restyle to lettered options + collapse-to-choice; add a generic "work card". |
| Plain-language rules + reviewer agent + allow/block lists | Per-tool modes (auto / when_told / ask / hand_off), per-chat Bypass | Add an NL rules box + reviewer pass on side-effect tools. |
| Templates (recipe), Team/Public link, install review, marketplace | 330 skills, 210-connector catalog, no bot sharing | Template export/import + gallery + starter bots. |
| Task board, Blocked → ping | Missions, PlanLanes | Board per project/channel. |
| Voice composer, iOS app, Slack/Teams, meetings | Web app only, Telegram/Discord | Mic in the composer; later Slack and a PWA. |
| Self-improvement, ops bot 1:1s, style guide from sent mail | Shared memory, SOUL identity | Can be built as starter bots/routines once bots + routines exist. |

### Suggested build order
1. **Bots as the core object** (data model + API + migration of the existing agent to "bot #1") and the **new sidebar**
   (folders, pinned tiles, chips, previews, unread), plus **New Bot by chat** and a **Settings panel**.
2. **Right panel**: routines per bot (editor, Test run, Run history, Active) + the bot's screen thumbnail.
3. **Bot-to-bot messaging + channels** (roster, inline system lines, a Chief-of-Staff front door).
4. **Restyled cards** (A/B/C choice, approvals, work cards), voice input, plain-language rules + reviewer.
5. **Templates + starter gallery** (export/import recipe, Team/Public link, install review).
6. **Live computer view + takeover + Teach a task**, **event triggers**, **task board**.
