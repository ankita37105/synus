# Getting started

You need two things to start: an account and a model key from an AI provider. You do not need a server.

> These guides say "Synus" for the instance you sign in to. That may be a hosted Synus or your own self-hosted hub. Where a page mentions Synus cloud, it means the built-in runner of that instance.

## 1. Sign up

Create an account with your email, a name and a password of 8 characters or more. You stay signed in for 30 days on that browser.

## 2. Add a model key

Synus is free. You bring your own key from an AI provider such as OpenAI, Anthropic, OpenRouter or Google.

1. Go to **Settings → Models** and scroll to **Add a key**.
2. Under **Where to keep this key**, select **Use on Synus (no server needed)**. If you already have a server, this option is not selected by default, so check it.
3. Pick your **Provider** and paste your **API key**.
4. Optional: enter a **Default model**. Leave it blank to use the suggestion.
5. Click **Test key**. Synus saves the key and checks it. If it works, pick a model from the list. If the check fails, Synus removes the key again, so you can paste a different one.
6. Click **Save key**.

Synus stores the key encrypted and never shows it again. For more detail, see [Model keys](model-keys.md).

## 3. Chat

Open a new chat and describe what you want done. The agent can search the web, read pages and create files for you, such as Word documents, PowerPoint slides and spreadsheets. You can also attach files and pictures. You see each step as it runs, and you can stop a task at any time.

The model list starts on **Auto model**. Synus then picks a good model from your keys for each message, and one that can see images when you attach pictures. To use a specific model instead, open the list, type part of its name in the search box and click it. See [Chats](chats.md#auto-model).

You can keep typing while the agent works. It picks up your new message at its next step.

Tasks that run on Synus have some limits, listed in [Files and tools](files-and-tools.md#limits-on-synus).

## 4. Optional: connect accounts

Go to **Settings → Connectors** to let the agent use Gmail, Google Calendar, Google Drive, GitHub and more than 200 other services. Actions that change something, such as sending an email, ask you for approval first. See [Connectors](connectors.md).

## 5. Optional: connect a server

A server is your own Linux machine, such as a VPS running Ubuntu or Debian. Connecting one lets the agent work on your own hardware, keeps project files there, and lets you lock your keys to that machine. See [Servers](servers.md).

You can skip any step. Synus shows a checklist of what is left.
