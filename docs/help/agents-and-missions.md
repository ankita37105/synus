# Helpers, Keep working and Bypass

How to let the agent keep going on its own, skip approval cards when you trust the work, and talk to the helpers it starts.

These features run on your own server. See [Servers](servers.md) if you have not connected one yet.

## Keep working (missions)

Turn on **Keep working** in the message box, then send your goal, for example "Grow the blog to 50 good posts". The agent works in rounds until the goal is done.

- Each round shows up as a task called **Mission · cycle 1**, **Mission · cycle 2** and so on. It ends with a short report of what got done.
- The agent keeps notes in a file called `TRACKER.md` in the project, so it knows where it left off.
- When a round finds nothing new, the agent waits a bit longer before the next one, up to 30 minutes. When there is real work, it carries on after about 2 minutes.
- There is a limit of 200 rounds per day. After that it waits until the next day (UTC).
- If your server is offline, the mission waits and carries on when it is back.

You can still write in the chat at any time. The agent takes your message into account and the mission keeps going.

### Pause, resume and stop

Use the mission bar at the top of the chat:

- **Pause**: no new rounds start. The round that is running finishes.
- **Resume**: starts a new round now.
- **Stop**: the mission ends. The chat stays as it is.

### When the agent needs you

If the agent cannot go on without you, for example it needs you to connect Gmail or add a token, the mission shows **Needs you** and lists what it needs. Do that, then click **Resume**.

When the agent decides the goal is reached, the mission shows **Done**.

### Catching up

When you come back to a chat, Synus shows what finished while you were away: the key results first, with the files they made, and anything waiting for you. The chat list shows a count of new results next to each chat.

## Bypass

Normally the agent asks before it runs commands or makes changes, and you approve each card. With **Bypass** on, it does not ask. This applies to the agent and all its helpers, in this chat only.

- Turn it on or off with the **Bypass** switch in the chat. It stays on for that chat until you turn it off.
- Some things are always blocked, even with Bypass: anything on your deny list, and commands that would wipe the server, such as deleting everything or formatting a disk.
- Use Bypass only for work you trust the agent to do without checking. It pairs well with **Keep working**, so a mission does not stop and wait for a card in the middle of the night.

For how approvals work without Bypass, see [Managing the agent](servers-managing.md#approvals).

## Helpers

For bigger jobs the agent starts helpers that each take one part of the work. Up to 16 can run at the same time.

- Open a helper to see its goal, its steps and the files it wrote. Files appear as soon as they are written, and you can preview or download them once the helper is done.
- By default you see the key findings. Click **Show all steps** to see every tool call and its result.
- With **Auto model**, each helper can get the model that suits its part: a strong one for hard work, a fast or cheap one for simple steps. The helper shows which model it used.

### Talking to a helper

- **While it works**: type in the helper's message box. It reads your message at its next step.
- **After it finished**: you can still write to it. Synus starts a new task in the same chat that picks up from the helper's goal, its summary and its files. The answer appears in the chat.

You can also pause, stop or retry a helper from its panel.
