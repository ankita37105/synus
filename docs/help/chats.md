# Chats

How the model is chosen, how to look at files in the chat, and what happens if you write while Synus is working.

## Auto model

**Auto model** is selected by default. It is pinned at the top of the model list. With Auto, Synus picks a model from your own keys for each message. It does not cost an extra model call.

How it picks:

- **Pictures attached**: a model that can see images.
- **Bigger jobs**: the best model you have, such as Claude Opus or GPT-5. This covers Deep or Team mode, long messages, code, and requests to build, write or analyse something, like a web page or a report.
- **Short chats**: a fast model, such as a Flash, Mini or Haiku model, so you get a quick answer.

The task shows which model Auto picked, for example **Auto · claude-opus-5-5**.

Auto only chooses from the keys you added in **Settings → Models** that are set to **Use on Synus**. With one key, it chooses among that key's models.

Auto also works in chats on your own server. There, the helpers the agent starts can each get a strong, fast or cheap model to suit their part. See [Helpers](agents-and-missions.md#helpers).

### Choosing a specific model

Open the model list in the message box, type part of the name in the search box, and click the model. Synus then uses that model until you change it. To go back, pick **Auto model** at the top of the list.

The **Auto** next to the server name is a different setting. It picks a server, not a model. See [Projects](projects.md).

## Previewing files

When the agent makes a file, you can look at it in the chat before you download it.

- Click **Preview** on the file card. The preview opens beside the chat. On a phone it fills the screen.
- When the agent makes a web page or an SVG picture in the chat you are watching, the preview opens on its own.
- **Preview** shows the file. **Code** shows the text behind it, for web pages, SVG, Markdown, CSV and JSON.
- For web pages, switch between **Desktop width** and **Mobile width** to see how the page looks on each.
- You can also **Copy code**, **Open in new tab** or close the preview.
- When you are happy with it, click **Download**.

You can preview web pages, SVG, Markdown, text, code, CSV (as a table), JSON, pictures and PDF. For other files, use **Download**.

### Web pages are kept apart

A web page in the preview runs in a sealed box. Its scripts work, but the page cannot see your Synus account and cannot reach the network. So a page that loads data from the internet will not get it in the preview. Images and fonts from `https://` addresses still show. Download the file and open it in your browser to see it fully.

## Sending a message while Synus is working

You do not have to wait. While a task runs, the message box says "Add a message — Synus will pick it up". Type and press Enter, or click Send. The **Stop** button stays next to it.

- **On Synus**: the agent reads your new message at its next step and takes it into account. If it was about to finish, it carries on and answers you.
- **On your own server**: the message waits and starts as soon as the current task ends.

## When the connection drops

Sometimes the link to the model provider breaks in the middle of an answer. Synus tries again on its own, up to 3 times. You see a step such as "Connection dropped, retrying (2/3)", and the half-written text is replaced by the new answer.

With **Auto model**, the last try uses another of your models, in case the first one is having trouble.

If every try fails, Synus keeps the text it already got and marks the task as failed. Send the message again, or try another model.

Long answers that hit the model's length limit are continued automatically, so they do not stop half way.

## When a model fails under Auto

With **Auto model**, a model sometimes fails: it is busy, you hit its limit, or the provider is down. Synus does not leave you with the error.

- The task ends with **Switched model after ...** and a line: "The model hit an error, so Synus moved this work to another model and kept going."
- Synus then starts a new turn in the same chat, a few seconds later, on another model, and carries on with your request.
- It does this up to 2 times in 30 minutes for one chat. If it still fails after that, you see the error and can send the message again.
- On Synus cloud, Auto moves to another model while the answer is being made, so you usually see no error at all. The **Switched model** step shows when work on your own server was moved.
- It only applies to Auto. If you picked one model yourself, you see that model's error.
- It does not apply when you stopped the task, the server is offline, or a spending limit was reached.

## Skills

Synus has a library of about 330 skills. You do not need to pick one. Before a task such as making a web page, a document or a spreadsheet, the agent looks for the skills that fit and follows them. You can see which skill it loaded in the task's steps. See [Files and tools](files-and-tools.md#skills).
