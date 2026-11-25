# Rules, reviewer, connectors and memory for a bot

Each bot has its own safety rules, its own reviewer setting, its own connector access and its own memory. Open the bot's **Settings** tab to change them.

These settings apply to one bot. They are separate from the account-wide rules in [Permissions](connectors.md#permission-rules).

## Rules

Under **Safety**, write rules in plain words. Write them the way you would brief a new team member. For example:

> Never email anyone outside example.com. Ask before spending money.

Rules can be up to 4,000 characters.

## Allow list and block list

- **Allow list**: sites, apps or actions the bot may use without asking.
- **Block list**: things the bot must never touch.

Type an entry and press Enter to add it. Each list holds up to 50 entries of up to 200 characters each.

Bypass does not lift the block list. Even in a chat with Bypass on, the bot cannot touch what is on the block list. See [Bypass](agents-and-missions.md#bypass).

## Reviewer

The reviewer is a second check on risky actions. Choose a mode under **Reviewer**.

| Mode | What happens |
|---|---|
| **Off** | There is no second check. The bot follows its rules on its own. This is the default. |
| **Review** | A reviewer checks risky actions first. It blocks them, or asks you when it is not sure. |
| **Strict** | Every risky action waits for the reviewer. Anything unclear comes to you. |

Turning the reviewer on costs one extra model call for each risky action.

### Reviewed actions

At the bottom of the **Settings** tab, **Reviewed** lists what this bot tried and what was decided. Each row shows:

- The verdict: **Approved**, **Blocked** or **Asked you**.
- Who decided: the reviewer, your block list, your allow list, connector access, an earlier decision, or you.
- A **Bypass** mark, if the chat was in Bypass when the action happened.

Click **Load more** to see older rows.

## Connectors

Under **Connectors**, each connector you have connected has one of three levels:

| Level | What the bot can do |
|---|---|
| **Off** | Nothing with this connector |
| **Read** | Look things up. It cannot change anything |
| **Write** | Look things up, and also send, create and change things |

Connect a service first in [Settings → Connectors](connectors.md). If none are connected, this section links you there. A change takes effect at once. If Synus cannot save it, the level goes back and a message says why.

## Memory

Under **Memory**, choose what the bot remembers.

- **Shared + its own** (the default). The bot reads the team memory that all your bots share. It also keeps notes of its own.
- **Only its own**. The bot keeps only its own notes. It does not read or write the shared team memory.

### The Memory page

Open **Memory** from the user menu at the bottom of the sidebar. It lists what your bots remember, from all of your servers.

- Search with the box at the top.
- Filter by **Kind**: Fact, Decision, Result, File, Preference or Note.
- Filter by **Whose**: All, Shared, or one bot.
- The **Project** and **Server** filters appear when you have more than one.
- Under **Things your bots know about**, click a name to see the memories linked to it.
- Delete a memory with its delete button.

## Voice messages

Click the microphone in the message box to record a voice message. Click it again to stop. Press Escape to throw the recording away.

The first time, your browser asks for permission to use the microphone. If you blocked it, allow it in your browser's site settings.

For now, a recording is attached to your message as an audio file. It is not turned into text in the message box.
