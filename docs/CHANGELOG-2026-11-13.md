# What is new: 13 November 2026

Plain-language release notes for the owner.

## What users can now do

### In cloud chats ("Use on Synus")

- **Long answers no longer die half-way.** If the model connection drops or the reply is cut off, Synus retries and carries on by itself. Replies and tool runs can also be longer.
- **Auto model.** Users can pick "Auto" and Synus chooses a model for each message.
- **Talk while it works.** A message sent while Synus is still busy is added to the current job instead of waiting or being lost.
- **Better skills, automatically.** Synus now picks the right skill for the request without being told. There are many new skills (for example slide decks, study notes, business plans, business letters, one-page web pages, posters and flyers, document summaries, data analysis, lifestyle help) and many existing ones are better labelled so they are found more often.
- **Web pages in the chat.** Synus can build a complete web page as one file. It opens in a preview panel beside the chat, and the user can open or download it.

### On connected servers (VPS)

- **Easier, safer install.** Adding a server over SSH is hardened, has a longer time limit, and says clearly what failed.
- **Steer a running task.** Users can send a correction to a task that is already running.
- **Files both ways.** Users send files to the server, and the server can send files back into the chat.
- **Approval cards with choices,** and questions from the agent ("which one do you want?") that the user answers in the chat.
- **Agent settings in the panel.** Connect Telegram or Discord with a token, change settings, and run a health check (diagnostics) from the server page.
- **Scheduled tasks report into chat.** Results of scheduled (cron) jobs show up in a chat, and the Scheduled page lists runs.
- **Use the hub's models.** A server can use the models the user already added on Synus. The key never sits on the server; the server gets a limited token instead.
- **Root actions with approval.** When a task needs administrator rights on the server, it asks the user first through a small, locked-down helper. Nothing runs as root without an approval card.
- **Safer updates.** Updates wait until the server has no running tasks. Release history is kept and a bad release can be rolled back.
- **A clearer "server not ready" message** instead of a silent failure while the agent restarts.

### Security fixes

Several issues found in review were fixed in this release, covering installs, file transfer, tokens and the helper that does root actions. See `docs/SECURITY.md`.

## What changes for existing servers when they update

- Servers update on their own, but each one **waits until it has no running tasks**. A busy server may update a few minutes later than the others.
- After the update the agent restarts. The server tells Synus it is back within a second or two of the agent becoming healthy.
- **Servers installed before this release should be repaired once** (server page → Repair, or re-run the install command). That adds the root helper (`synus-priv`), the shared inbox/outbox folders and the tighter service settings. A normal automatic update only replaces the agent and the link.
- Existing chats, files, skills and saved keys are kept.
- The database gets new migrations (010 install jobs, 011 user settings). They run automatically when the hub starts and only add things.
- Each user can turn automatic server updates off in Settings → Servers ("Update my servers automatically").
- Files the agent creates now go to `/var/lib/synus-outbox` and attachments arrive in `/var/lib/synus-inbox` on the server (created by the installer).
- The old `--allow-apt` install option now does nothing. Package installs, nginx, certificates and firewall changes are done through the root helper, and each one asks for approval in chat.

## Settings on the hub (env)

| Setting | Required? | What to do |
|---|---|---|
| `SYNUS_TOKEN_SECRET` | Yes | **Keep it exactly as it is.** Login sessions depend on it, and so do the new server model tokens (`snl_`). If it changes, everyone is logged out. Check `docs/DEPLOY.md` before rotating it. |
| `SYNUS_MASTER_KEY` | Yes (already) | Unchanged. It must never be lost or changed. |
| `SYNUS_INSTALL_TIMEOUT` | Optional | How long one SSH install may take, for example `60m`. Default is 45 minutes. Raise it only for very slow servers. |
| `SYNUS_NODE_LLM_DAILY_BUDGET` | Optional | Model requests per day one user's servers can send through the hub. Default 5000. Over the limit the hub answers 429. |

No other new settings are required. Details are in `docs/DEPLOY.md`.

## Known limits

- **"Always allow" on approval cards** cannot be turned off yet; it is still offered.
- **Server-to-server work** can be switched off per server on the server's page ("Accept work from my other servers").
- **Admins can roll back or pin a release** from the new Releases section of the admin page.
- **Real VPS install not yet proven.** It passes the local end-to-end harness (290 checks), but the full install on a fresh real server has not been run yet; try one VPS first.
- **A server's agent can use any of the owner's Synus-stored model keys** (within the per-server rate limit and the daily budget), not only the key chosen for that chat.
- **Rate limits reset on hub restart** unless Valkey is set up.
- **Telegram and Discord:** anyone who can message the bot may reach the agent unless the pairing steps are followed. Tell users to complete pairing.
- **Local models over plain http** on a server are only accepted on loopback addresses.
- Retries and auto-continue make long answers more reliable but cannot guarantee a result if the model provider is down for a long time.
