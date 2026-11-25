# Bots

A bot is a named assistant with its own job, chats, routines and settings. You can have many bots. Each bot has one main chat, and it can have extra threads.

Your first bot is your **default bot**. Chats you made before bots existed belong to it.

## Create a bot

1. Click **+** at the top of the sidebar, then **New bot**.
2. Fill in the fields:
   - **Name**: required, up to 40 characters.
   - **Label**: optional, up to 24 characters. It shows as a small chip next to the name, for example "Research".
   - **Look**: pick a shape and a colour. A random look is chosen for you.
   - **Instructions**: optional, up to 8,000 characters. Write it like a job description. Say what the bot owns, what good looks like, and when it should stop and ask you.
3. Click **Create bot**. Synus opens the bot's main chat.

You can change all of these later in the bot's settings.

To make a bot by answering a few questions instead, see [New bot by chat](bot-templates.md#new-bot-by-chat).

## Main chat and threads

Each bot has:

- **Main chat**. It shows as `Chat with <name>` at the top of the **Threads** tab.
- **Extra threads**. Use them for a side task, so the main chat stays clear. Click **New thread** in the **Threads** tab. The new-chat icon at the top of the sidebar also opens a new thread with the bot you are viewing.

To delete an extra thread, hover over it in the **Threads** tab, click the trash icon, and confirm. Its messages are removed for good. The main chat cannot be deleted.

## The right panel

Each bot's chats open with a right panel beside them. On a wide screen it stays open next to the chat. On a narrow screen it opens as a sheet over the chat.

| Tab | What it shows |
|---|---|
| **Threads** | The main chat and the extra threads |
| **Helpers** | The helpers that the bot started. See [Helpers, Keep working and Bypass](agents-and-missions.md) |
| **Files** | Files used in this bot's chats |
| **Routines** | The bot's routines. See [Routines](routines.md) |
| **Board** | The bot's board. See [Board, work log and Inbox](board-worklog-inbox.md) |
| **Work log** | What the bot has done, newest first |
| **Settings** | The bot's settings, rules, connectors and reviewed actions |

To open **Settings** quickly, click the bot's name at the top of a chat.

The settings are grouped into sections:

- **Identity**: look, name, label and instructions.
- **Brain & place**: the **Model** (Auto, or one model you pick) and **Runs on** (Auto, Synus cloud, or one of your servers). Also **Notifications**, which tells you when the bot finishes or needs you.
- **Memory**: see [Rules, reviewer, connectors and memory](bot-rules-and-memory.md).
- **Safety**: rules, the allow list, the block list and the reviewer.
- **Spend**: this month's model cost. You can set a monthly budget. The bot pauses and asks you when it reaches it.
- **Connectors** and **Reviewed**: see [Rules, reviewer, connectors and memory](bot-rules-and-memory.md).

When you change something, **Save** and **Cancel** appear at the bottom.

## Pin, hide and archive

- **Pin to top**: turn on **Pin to top** in **Settings**. Pinned bots show as tiles at the top of the sidebar.
- **Hide from the list**: turn on **Hide from the list** in **Settings**. The bot moves to a **Hidden bots** section at the bottom of the sidebar. Open that section to find it.
- **Archive bot**: click **Archive bot** in **Settings**, then confirm. The bot leaves your list and stops working on its own. Its chats are kept. The default bot cannot be archived, and you always need at least one bot that is not archived.

Restoring an archived bot is not available in the app yet.

## Folders

Folders group bots in the sidebar.

1. Click **+** at the top of the sidebar, then **New folder**.
2. Type a name, up to 40 characters. You can have up to 50 folders.
3. Click a folder's header to open or close it.

Bots that are not in a folder appear under **Unassigned**.

To put a bot in a folder, create it from that folder's add button. Moving an existing bot into a folder is not available in the app yet.

## Where old chats went

Chats from before bots existed now belong to your default bot. You find them in the default bot's **Threads** tab.

## Long chats start a fresh context

A chat cannot grow forever. When a chat gets long, the bot starts a fresh session for your next message. This happens when either of these is true:

- The chat holds about 60,000 tokens of text. This is an estimate.
- More than 6 hours pass with no message.

The chat stays the same. Every message stays on screen. The bot keeps a short summary of the earlier messages and the last 20 messages, so it can carry on. A line that reads "Fresh context — earlier chat summarised" marks the change. Details from much earlier may now be only in the summary.

Routine runs, helper tasks and chats that run a Keep working mission do not start a fresh context this way. If you run your own server, the operator can change these limits.
