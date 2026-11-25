# Bots working together

Bots can message each other. You can also put several bots in one channel, so they answer in the same chat.

## Ask a bot to message another bot

In a bot's chat, ask for it in plain words, and name the other bot:

> Ask Scout for this week's numbers, then summarise them.

Your bot sends the message with its own message tool. Then:

1. Your bot's chat shows a **Messaged** line with Scout's name.
2. Scout's main chat starts a new task. Scout's main chat shows a **Message from** line with your bot's name.
3. When Scout finishes, its answer goes back to your bot. If your bot is still working, it gets the answer during its run. Otherwise it starts a new task in its main chat.

The answer goes back once. It does not start another round of messages.

A message from one bot never turns on Bypass in the other bot's chat. See [Bypass](agents-and-missions.md#bypass).

To read what the bots said, click a **Messaged** line, a **Message from** line or a **N messages with** line. Synus opens the messages between the bots. A bot can see the names of your other bots, so it can find the one you name.

## Channels

A channel is a group chat with up to 6 bots.

To make one:

1. In the sidebar, find the **Channels** section and click **+** (New channel).
2. Type a name, if you want one.
3. Pick up to 6 bots. The first bot you pick is the **lead**.
4. Click **Create channel**.

How a channel answers:

- To ask a bot, type `@` and its name. The bot you name answers. You can name several bots, and each one answers.
- If you name no bot, the lead answers.
- Each answer shows the name of the bot that wrote it.

To change who is in a channel, open its member list:

- **Add member**: search your bots and add one. A channel holds up to 6 bots.
- **Make lead**: the lead answers when you do not name a bot.
- **Remove from channel**: the bot leaves the channel. You cannot remove the last bot.

The bot marked **Lead** is the one the channel header names under "Answers by default".

## Loop limits

Bots can message each other, so they could keep messaging in a loop. Synus stops loops with these limits. Your hub operator can change the numbers.

| Limit | What it does |
|---|---|
| **Chain length** | A chain of bot messages stops after four steps. |
| **Pair rate** | Two bots can send each other at most 6 messages in 10 minutes, in either direction. |
| **Hourly budget** | You can send at most 60 bot messages an hour, across all your bots. |
| **Answers** | An answer goes back once. It does not start another round of messages. |
| **No answer needed** | A bot can send a message that needs no reply. The answer is saved, but it does not wake the sender. |

If the other bot runs on a server that is offline, its message is not sent.

## When a limit stops a message

The message is refused. The bot that sent it gets a line in its chat, in amber, that says what stopped it. For example: "Stopped: these bots messaged each other too often."

To deal with it:

- Read the exchange to see what the bots were doing.
- Change the bots' instructions, or the rules you set for them, so they do not send the same request again.
- Wait. The pair rate and the hourly budget are counted over time, so they free up again.
