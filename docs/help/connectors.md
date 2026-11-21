# Connectors

A connector lets the agent use an account or service you already have, such as Gmail, Google Calendar, Google Drive, GitHub, Notion or Slack. Once it is connected, the agent can look things up in it and, when you allow it, take actions in it.

You connect each account once. After that, both Synus's own agent and the agents on your servers can use it.

Manage your connectors in **Settings → Connectors**.

## Three ways to connect

| Way | What you do | Used for |
|---|---|---|
| **Sign in** | Click **Connect**, sign in on the provider's own page, and allow the permissions. You come back to Synus when it is done. | Most apps, including Google and GitHub |
| **API key** | Paste the key or token from the app's settings. It is stored encrypted on Synus. | Apps that give you a key |
| **Runs on your server** | Pick one of your servers. The agent on that server installs and runs the connector. | Tools that work next to your own files or data. Needs a [connected server](servers.md). |

With **Sign in**, you never type your password into Synus. With **Runs on your server**, the connector's keys go into the [Env vault](env-vault.md) on that server, encrypted so only that server can read them.

## Google and GitHub

Google and GitHub are built in. Each one is a single sign-in.

- **Google** covers Gmail (search, read, draft and send email), Google Calendar (list, create and change events) and Google Drive (search, read and upload files). You choose which of these to allow when you connect.
- **GitHub** lets the agent search code, read repositories and issues, open issues and comment. GitHub asks for access to your repositories, public and private.

If Google shows a warning when you connect, see [Troubleshooting](troubleshooting.md#google-says-the-app-is-unverified).

## Browse the catalog

**Settings → Connectors → Browse connectors** lists 210 apps and services. Search by name or by what the connector does, or filter by category.

Each card shows how it connects: **Sign in**, **API key** or **Runs on your server**. Today, 124 connectors use sign-in, 30 use an API key, and 56 run on your server.

| Category | Connectors |
|---|---|
| Automation | 15 |
| CRM & Support | 13 |
| Cloud & Infra | 10 |
| Commerce & Finance | 20 |
| Communication | 14 |
| Data & Search | 16 |
| Design & Media | 13 |
| Developer | 16 |
| Docs & Storage | 11 |
| Email & Calendar | 3 |
| HR & Legal | 12 |
| Knowledge & Learning | 12 |
| Marketing & Analytics | 15 |
| Other | 10 |
| Project Management | 14 |
| Social & Content | 13 |
| Travel & Lifestyle | 3 |
| **Total** | **210** |

The Email & Calendar category includes Google's own Gmail and Google Calendar servers, and Outlook / Microsoft 365.

## Add a custom MCP server

If the app you need is not in the catalog, click **Add custom MCP server**. MCP is a standard way for apps to give AI agents tools. Any hosted MCP server works. Fill in:

1. **Name**. This is how the connector appears in Synus. Its tools show up as `name__tool`, for example `notes__search`.
2. **Server URL**. It must start with `https://`. Synus connects to it from the internet, so it must be reachable there. Addresses on private networks and on localhost are blocked.
3. **Authentication**. Choose **None**, **Bearer token**, or **Custom header** (for example `X-API-Key`). Your token or key is stored encrypted.

When you add the server, Synus connects to it and lists its tools. If Synus cannot reach the server, nothing is saved and you see the reason.

## Approvals

Some actions change things outside Synus. Examples are sending an email, creating or changing a calendar event, uploading a file to Drive, and opening a GitHub issue or commenting on one. For these, the agent asks you first.

When this happens, an approval card appears in the chat. It shows the action and its details.

- **Allow once** lets the action go ahead.
- **Deny** stops it. The agent will not retry it and will tell you instead.
- If you do not answer within **10 minutes**, the action does not happen. The agent tells you so, and the task carries on.

Reading and searching, such as looking through your email, does not need approval.

## Permission rules

Rules let you decide ahead of time. Open **Settings → Permissions**, click **Add rule**, describe the action in plain language, and choose what should happen.

| Choice | What happens |
|---|---|
| **Do it automatically** | The agent does the action without asking. |
| **Only when I ask** | The agent does the action only when you ask for it in chat. For connector actions, it currently works like **Ask me first**. |
| **Ask me first** | An approval card appears every time. |
| **Hand it to me** | The agent does not do the action. It tells you what to do, and you do it yourself. |

Rules match by phrase, so write them the way the action is named:

- "Send email"
- "Create calendar events" or "Update calendar events"
- "Upload files to Google Drive"
- "Create GitHub issues" or "Comment on GitHub"

To cover every action of one connector, name the connector in the rule, for example "Notion".

If more than one rule matches, the stricter one wins. **Hand it to me** beats **Ask me first**, and **Ask me first** beats **Do it automatically**. If no rule matches a connector action, the agent asks you first.

## Check, disconnect and reconnect

Each connector in **Settings → Connectors** shows a status:

- **Connected**: ready to use.
- **Needs sign-in**: the access has expired. See [Troubleshooting](troubleshooting.md#a-connector-says-needs-sign-in).
- **Error**: something went wrong. Try **Test** first, then reconnect.

Click **Test** to check that a connector works. Synus tells you how many tools it found.

To disconnect a connector, click **Disconnect** and confirm. Synus deletes the stored access and, where the provider allows it, revokes it there. The agents can no longer use that connector. To use it again, connect it again.

## Privacy

- **Stored encrypted.** Access tokens and API keys are stored encrypted on Synus. Synus unlocks them only in memory, to make the call you asked for.
- **Logins stay on Synus.** Your account logins never land on your servers. Servers reach connectors through Synus. A server only gets a Synus connector token, which works only through Synus and is replaced each time the server reconnects.
- **Runs on your server.** These connectors run on your server, so their keys are kept there, encrypted in the Env vault.
- **Audit log, no message content.** Each connector call is recorded with who made it, which connector and tool, which task, and when. Message contents are not logged.
- **Easy to undo.** Disconnecting deletes the stored access and revokes it where the provider allows.

## Running your own Synus

If you run your own Synus hub, the setup guide for Google and GitHub sign-in is in [GOOGLE-OAUTH.md](../GOOGLE-OAUTH.md). The Google connectors stay hidden until the hub has its client ID and secret.
