# Files and tools

The agent has built-in tools. It uses them on its own when they help, and you see each step as it happens.

## Web search

The agent can search the web and use the results in its answer. No key or setup is needed.

## Reading pages

The agent can open a web page and read its text. Pages are limited to 2 MB. For safety, it cannot open private network or local addresses.

## Creating files

Ask for a document and the agent makes a file you can download:

- Word (`.docx`)
- PDF
- Excel (`.xlsx`) and CSV
- Markdown, plain text (`.txt`) and HTML

Example: "Make a one-page PDF summary of this" or "Put these numbers in an Excel sheet." Files download as attachments.

## Uploading files

Attach files to a chat so the agent can use them. It can read the text of `.txt`, `.md`, `.csv`, `.docx` and `.pdf` files.

| Limit | Size |
|---|---|
| Per file | 20 MB |
| Total per account | 500 MB |

Delete old files to free up space. An upload that would take you over the total is refused.

## Limits on Synus

These limits apply to tasks that run on Synus itself, not on your own server:

- Up to **12 steps** per task.
- Up to **10 minutes** per task. Time spent waiting for your approval does not count.
- Up to **2 tasks at a time** per account. A third task is refused until one of the two finishes.

For bigger jobs, connect a [server](servers.md).

## Connected accounts

If you connect accounts such as Gmail, Google Calendar, Google Drive or GitHub, the agent can use them too. See [Connectors](connectors.md). Actions that change something ask for your approval first, unless your [permission rules](connectors.md#permission-rules) allow them.
