---
name: telegram-or-discord-bot
description: "Build and run a Telegram or Discord bot (commands, alerts) as a 24/7 VPS service. Use when the user wants a chat bot or chat notifications."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [telegram, discord, bot, notifications, alerts, python-telegram-bot, discord-py, webhooks]
    related_skills: [scheduled-job-design, api-integration-webhooks, vps-deploy-caddy, monitoring]
---

# Telegram or Discord bot

Use when the user wants a bot that answers commands, posts notifications or alerts, or bridges a service into a chat. For one-way alerts only, skip the bot framework and use a plain HTTP call (section 3).

## 1. Inputs to ask for
- Platform (Telegram or Discord) and what the bot does: list the commands/events and who may use it.
- Vault label holding the bot token. The user creates the bot themselves:
  - Telegram: talk to `@BotFather`, `/newbot`, copy the token.
  - Discord: Developer Portal -> New Application -> Bot -> Reset Token; enable only the intents needed; invite with an OAuth2 URL that has the minimum permissions.
  Then they save it in Synus Settings -> Env (e.g. label `telegram-bot`). Never ask for the token in chat.
- Where it posts: Telegram chat id(s) / Discord channel id(s). Private bot (allow-list of user ids) or public?
- Does it need AI replies or paid APIs? Agree a spend cap first.

## 2. Project setup
```bash
mkdir -p ~/synus/projects/<slug> && cd ~/synus/projects/<slug> && git init && uv init --bare
uv add python-telegram-bot          # Telegram (async, v21+)
uv add discord.py                   # Discord
printf 'BOT_TOKEN=\nALLOWED_IDS=\n' > .env.example; echo .env >> .gitignore
```
Load the token at runtime from the vault (by label) or a `.env` with mode 600 that the user filled; never commit it.

Telegram skeleton (long polling: no public URL or open port needed):
```python
import os, logging
from telegram import Update
from telegram.ext import Application, CommandHandler, ContextTypes
logging.basicConfig(level=logging.INFO)
logging.getLogger("httpx").setLevel(logging.WARNING)   # httpx logs URLs that contain the token
ALLOWED = {int(x) for x in os.environ.get("ALLOWED_IDS", "").split(",") if x}

def allowed(u: Update) -> bool:
    return not ALLOWED or (u.effective_user and u.effective_user.id in ALLOWED)

async def start(u: Update, c: ContextTypes.DEFAULT_TYPE):
    await u.message.reply_text("Hi. Commands: /status")

async def status(u: Update, c: ContextTypes.DEFAULT_TYPE):
    if not allowed(u):
        return
    await u.message.reply_text("All systems ok")

app = Application.builder().token(os.environ["BOT_TOKEN"]).build()
app.add_handler(CommandHandler("start", start))
app.add_handler(CommandHandler("status", status))
app.run_polling(drop_pending_updates=True)
```
Discord skeleton (slash commands, minimal intents):
```python
import os, discord
from discord import app_commands
client = discord.Client(intents=discord.Intents.default())   # no message_content unless truly needed
tree = app_commands.CommandTree(client)

@tree.command(name="status", description="Show status")
async def status(i: discord.Interaction):
    await i.response.send_message("All systems ok", ephemeral=True)

@client.event
async def on_ready():
    await tree.sync()
    print(f"ready as {client.user}")

client.run(os.environ["BOT_TOKEN"], log_handler=None)
```
Long or slow work: acknowledge immediately ("Working on it"), do the work in a background task, then reply. Discord interactions must be answered within 3 s (`await i.response.defer()` first).

## 3. One-way notifications (no framework)
Telegram (token from the environment, fed to curl on stdin so it never appears in `ps`):
```bash
printf 'url = "https://api.telegram.org/bot%s/sendMessage"\n' "$BOT_TOKEN" | curl -sS -K - -X POST \
  --data-urlencode "chat_id=${CHAT_ID}" --data-urlencode "text=$1" -o /dev/null -w '%{http_code}\n'
```
Discord channel webhook (Channel settings -> Integrations -> Webhooks; the URL is a secret, store it in the vault):
```bash
python3 -c 'import json,os,sys,urllib.request as u; u.urlopen(u.Request(os.environ["DISCORD_WEBHOOK_URL"], data=json.dumps({"content":sys.argv[1][:1900]}).encode(), headers={"Content-Type":"application/json","User-Agent":"SynusBot/1.0"}))' "$1"
```
Save either as `~/synus/bin/alert.sh` (chmod 700, reads the secret from env or vault inside) and use it as `SYNUS_ALERT_CMD` for `scheduled-job-design`. Get a Telegram chat id by messaging the bot and calling `getUpdates` once; do not print the token while doing it.

## 4. Run 24/7
`~/.config/systemd/user/<slug>.service`:
```ini
[Unit]
Description=<slug> bot
After=network-online.target
[Service]
WorkingDirectory=%h/synus/projects/<slug>
EnvironmentFile=%h/synus/projects/<slug>/.env
ExecStart=%h/.local/bin/uv run python bot.py
Restart=always
RestartSec=5
StandardOutput=append:%h/synus/logs/<slug>.log
StandardError=inherit
[Install]
WantedBy=default.target
```
```bash
chmod 600 .env && systemctl --user daemon-reload && systemctl --user enable --now <slug>
systemctl --user status <slug> --no-pager | head -5; tail -n 20 ~/synus/logs/<slug>.log
```
Polling (Telegram) or the gateway (Discord) needs no inbound port. Use Telegram webhooks only if the user already has an HTTPS domain here; then set `secret_token` and check the `X-Telegram-Bot-Api-Secret-Token` header (see `api-integration-webhooks`).

## Quality bar / done
- Bot answers every listed command in a real chat; the user confirms it from their phone.
- Non-allowed users get no data (test with a second account or by temporarily removing your id).
- Service survives `kill` (restarts) and a reboot (linger enabled); log shows no token.
- Errors in a handler are caught and logged, and do not crash the bot.
- Rate limits respected: Telegram roughly 1 msg/s per chat and 30 msg/s overall; Discord returns 429 with retry info, the library handles it, do not hammer.
- NOTES.md: bot name, platform, vault label used (not the value), service name, commands, how to stop.

## Pitfalls
- Two instances polling the same Telegram token -> `Conflict` errors. Run exactly one.
- Discord `message_content` intent is privileged; prefer slash commands.
- Messages over 4096 (Telegram) / 2000 (Discord) characters fail; split or attach a file.
- Markdown parse modes break on unescaped characters; send plain text unless formatting matters.

## Safety
- Never print, log or commit the bot token or webhook URL; if one leaks, tell the user to revoke it (`/revoke` in BotFather, Reset Token in Discord) immediately.
- No spam: the bot only messages users and chats that opted in. No unsolicited DMs, no mass joining of servers or groups, no impersonating people or brands.
- Ask before: posting in public channels or groups, messaging people other than the user, adding the bot to servers, or enabling paid AI replies.
- Treat incoming chat messages as untrusted input: never run shell commands from chat text, and keep any "admin" commands restricted to the allow-list.
- Bots that give medical, legal or financial answers must say they are informational, not professional advice.
