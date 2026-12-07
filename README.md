<div align="center">

# Synus

### Your own team of AI bots. Open source. Any model. Your servers.

**The open, self-hosted alternative to Grok Bots and ChatGPT agents.**

[![License: MIT](https://img.shields.io/badge/license-MIT-black.svg)](LICENSE)
[![Go](https://img.shields.io/badge/hub-Go-00ADD8.svg)](engine-go/)
[![SvelteKit](https://img.shields.io/badge/web-SvelteKit-FF3E00.svg)](web-panel/)
[![Self-hosted](https://img.shields.io/badge/self--hosted-yes-2ea44f.svg)](#self-host-with-docker-compose)
[![PRs welcome](https://img.shields.io/badge/PRs-welcome-blueviolet.svg)](CONTRIBUTING.md)

[Quick start](#quick-start) · [Features](#what-makes-synus-different) · [Compare](#synus-vs-closed-bot-platforms) · [Docs](#documentation) · [Contribute](#contributing)

</div>

---

Imagine a group chat where your coworkers are AI bots. One reads your inbox every morning and writes you a brief. One watches your GitHub releases. One researches a market while you sleep and keeps going until the report is done. They message each other, hand work off, and ask you before anything leaves the building.

Closed platforms now sell that dream, but on their terms: their model, their cloud, their prices, your data on their servers.

**Synus gives you the same idea with no strings attached.** It is a complete bot platform you can read, fork and run yourself. Bring a key from any AI provider, plug in your own Linux server if you want, and run as many bots as your hardware can carry.

> **Status:** in active development and moving fast. Star the repo to follow along, and issues and pull requests are very welcome.

## What makes Synus different

### 🤖 Bots that are coworkers, not chat windows
Every bot has a name, a job description, its own memory, its own connected apps and its own schedule. Start from a gallery of templates (daily brief, inbox triage, research desk, release watcher and more) or just describe the bot you want in chat and Synus builds it.

### 🔁 Missions that don't stop at one answer
Turn on **Keep working**, give a goal, and walk away. The agent works in rounds, keeps notes on its progress, recovers from errors and carries on until the goal is actually done. You can still drop in mid-run to steer it.

### 👥 Bots that work as a team
Group channels with `@mentions`, direct bot-to-bot messages, helpers (subagents) that spawn their own helpers, and built-in loop limits so a team never runs away with your budget.

### 🧠 Any model, with automatic failover
OpenAI, Anthropic, OpenRouter, any OpenAI-compatible endpoint, or your own. The **Auto** model picks a good model from your keys for every message and silently switches to another provider when one is rate-limited or down. You are never locked to one vendor.

### 🖥️ Your own server, with one command
Connect any Ubuntu or Debian VPS. The agent runs there with a real terminal, browser and files, scales to dozens of parallel tasks per server, and updates itself with automatic rollback. The server dials out to the hub, so no open ports are needed. Add more servers and Synus spreads the work across them.

### 🔐 A vault you can actually trust
Model keys, API keys and website logins live in an encrypted vault. Mark a key **Locked to my server** and it is encrypted in your browser, so only your server can open it. Not even the hub can read it.

### 🔌 210 connectors and counting
Gmail, Google Calendar, Drive, GitHub and a catalog of 210 apps and services. Anything that changes something asks for your approval first.

### ⏰ Routines and webhooks
Run any bot on a timer or trigger it from a webhook, with run history and one-click test runs.

### 📦 One binary, one container
The whole hub is a single Go binary. SQLite out of the box, Postgres when you grow. Deploy it on a $5 VPS, Coolify, or your laptop.

## Synus vs. closed bot platforms

| | **Synus** | Grok Bots | ChatGPT agents / GPTs |
| --- | :---: | :---: | :---: |
| Open source (MIT) | ✅ | ❌ | ❌ |
| Self-host the whole platform | ✅ | ❌ | ❌ |
| Choose any model provider (BYOK) | ✅ | ❌ xAI models | ❌ OpenAI models |
| Automatic failover across providers | ✅ | ❌ | ❌ |
| Run the agent on your own server | ✅ | ❌ vendor cloud | ❌ vendor cloud |
| Keys encrypted so only your server can read them | ✅ | ❌ | ❌ |
| Your data stays in your database | ✅ | ❌ | ❌ |
| Long-running missions that keep working | ✅ | ✅ | ✅ |
| Bots that message and hand off to each other | ✅ | ✅ | ⚠️ limited |
| Scheduled routines and webhooks | ✅ | ✅ | ⚠️ limited |
| Pay only for the model tokens you use | ✅ | ❌ subscription | ❌ subscription |
| Read, audit and change every line | ✅ | ❌ | ❌ |

<sub>Based on each product's public information as of December 2026; features change, so check the vendors' own pages. Grok and ChatGPT are trademarks of their owners. Synus is an independent project and is not affiliated with xAI or OpenAI.</sub>

**In short:** the closed platforms rent you a bot. Synus gives you the whole factory.

## How it fits together

```
   Browser (SvelteKit web app)
        |
        |  HTTPS  REST      /api/*
        |  WSS    live sync /api/sync   (replay by seq_id, nothing missed)
        v
+--------------------------------------------------+
|  Synus hub  (one Go binary, one container)       |
|  accounts, chats, bots, missions, connectors,    |
|  encrypted vault, built-in cloud agent,          |
|  node link, installer + agent bundle server      |
|  SQLite (default) or Postgres                    |
+--------------------------------------------------+
        ^
        |  WSS, opened BY the server (no open ports needed)
        |
+--------------------------------------------------+
|  Your Linux server (optional)                    |
|  synus-link (Go)  --localhost-->  Synus agent    |
|                                   (Python)       |
+--------------------------------------------------+
```

| Part | What it does | Code |
| --- | --- | --- |
| **Hub** | Accounts, chats, live sync, model keys, connectors, files, the built-in agent ("Synus cloud"), the node link, the server installer and the agent bundle server. | `engine-go/` (Go, binary `synus-hub`) |
| **Web app** | Chat, bots, onboarding, servers, connectors, settings. Served by the hub. | `web-panel/` (SvelteKit + Svelte 5) |
| **synus-link** | Small daemon on your server. Keeps a secure outbound connection to the hub, unseals keys, runs tasks on the local agent, and handles updates with automatic rollback. | `link/` (Go) |
| **Synus agent** | The agent that does the work on your server: tools, approvals, schedules, helpers. A fork of [Hermes Agent](agent/README.md) plus Synus changes. | `agent/` (Python) |

The full picture, including data flows for sealed secrets, server setup, chats and updates, is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Quick start

### Run it locally (development)

You need Go (see `engine-go/go.mod` for the version), a C compiler for cgo (SQLite), Node.js 20 and a POSIX shell (Git Bash works on Windows).

```bash
git clone https://github.com/ankita37105/synus.git
cd synus
make dev
```

`make dev` starts the hub on port 8642 and the web app dev server on http://localhost:5173. On first run it creates a local token secret and master key in `.dev-data/` (git-ignored), so no setup is needed.

Prefer to run the two halves yourself:

```bash
# Terminal 1: the hub on :8642 (needs SYNUS_TOKEN_SECRET, see Configuration)
cd engine-go && CGO_ENABLED=1 go run -tags sqlite_fts5 ./cmd/synus-hub

# Terminal 2: the web app
cd web-panel && npm install && npm run dev
```

Then open the web app, sign up (the first account becomes the admin), add a model key under **Settings → Models**, and start a chat.

Other handy targets:

```bash
make test    # Go tests with -race and the sqlite_fts5 tag
make vet     # go vet
make build   # build the web app and the hub binary into bin/
make seed    # demo user and sample chat against a running hub
make key     # print a fresh random secret
make backup  # back up the data folder
```

### Self-host with Docker Compose

```bash
git clone https://github.com/ankita37105/synus.git
cd synus

# Create .env with your secrets (see Configuration below)
echo "SYNUS_TOKEN_SECRET=$(openssl rand -base64 32)" >> .env
echo "SYNUS_MASTER_KEY=$(openssl rand -base64 32)"   >> .env

docker compose up -d --build
curl http://127.0.0.1:8642/api/health
```

The compose file runs a single `synus-hub` container with one persistent volume (`synus-data`, mounted at `/data`). The port is bound to localhost only, so put a TLS reverse proxy (Caddy, Nginx, Traefik, Coolify and so on) in front of it for public access. Postgres (with pgvector) and Valkey are included as commented-out optional services.

To connect a real server, the hub needs a public HTTPS address. See [docs/DEPLOY.md](docs/DEPLOY.md) for the full guide, including Coolify, Postgres, backups and updates.

## Configuration

Settings come from environment variables. Only names are listed here. Generate secrets with `openssl rand -base64 32` (or `make key`) and never commit them.

**Required**

| Variable | What it is for |
| --- | --- |
| `SYNUS_TOKEN_SECRET` | Signs login sessions. Must decode to at least 32 bytes. Changing it signs everyone out. |
| `SYNUS_MASTER_KEY` | Encrypts keys and connector tokens stored on the hub. Strongly recommended; if unset it is derived from `SYNUS_TOKEN_SECRET`. Never change or lose it, or stored keys become unreadable. |

**Recommended**

| Variable | What it is for |
| --- | --- |
| `DATABASE_URL` | Postgres connection string. When set, the hub uses Postgres; when unset, SQLite in the data folder. |

**Optional**

| Variable | What it is for |
| --- | --- |
| `SYNUS_GOOGLE_CLIENT_ID`, `SYNUS_GOOGLE_CLIENT_SECRET` | Gmail, Calendar and Drive connectors. See [docs/GOOGLE-OAUTH.md](docs/GOOGLE-OAUTH.md). |
| `SYNUS_GITHUB_CLIENT_ID`, `SYNUS_GITHUB_CLIENT_SECRET` | GitHub connector. Same guide. |
| `SYNUS_PUBLIC_URL` | The hub's public https address, if not detected from your platform. |
| `VALKEY_URL` | Only for running more than one hub replica. |
| `SYNUS_ADDR`, `SYNUS_DATA_DIR` | Listen address and data folder (the image sets sensible defaults). |

There are more tunables (install timeouts, budgets, custom catalogs). The complete list is in [docs/DEPLOY.md](docs/DEPLOY.md).

## Repo map

```
engine-go/           The hub (Go). Entry point: cmd/synus-hub.
web-panel/           The web app (SvelteKit).
link/                synus-link, the daemon that runs on your server (Go).
agent/               The Synus agent, a fork of Hermes Agent, plus the bundle build scripts.
connectors-catalog/  The connector catalog (catalog.json) and candidates awaiting review.
bot-templates/       Ready-made bots for the template gallery.
bot-packs/           Bundles of bots that work together.
deploy/              Server install and uninstall scripts, and hosting notes.
landing/             Static landing page, privacy policy and terms.
tests/               End-to-end, load and server tests.
scripts/             Dev, seed, backup and key helpers used by the Makefile.
docs/                User guides (docs/help/) and developer docs.
archive/             Frozen code that is not built.
Dockerfile           Builds the hub image (web app, hub, agent bundle, synus-link).
docker-compose.yml   Single-container self-host setup.
Makefile             dev, build, test, vet, seed, backup, docker, key.
```

## Documentation

**Using Synus**

- [Help index](docs/help/README.md): every user guide in one list.
- [Getting started](docs/help/getting-started.md): sign up, add a model key, send your first message.
- [Bots](docs/help/bots.md), [Routines](docs/help/routines.md), [Channels](docs/help/channels.md)
- [Helpers, Keep working and Bypass](docs/help/agents-and-missions.md): missions that keep going.
- [Model keys](docs/help/model-keys.md), [Env vault](docs/help/env-vault.md), [Connectors](docs/help/connectors.md)
- [Servers](docs/help/servers.md) and [Server problems](docs/help/servers-troubleshooting.md)
- [Troubleshooting](docs/help/troubleshooting.md)

**Building and running Synus**

- [Onboarding](docs/ONBOARDING.md): developer setup and a deeper repo map.
- [Architecture](docs/ARCHITECTURE.md): the parts and how they talk.
- [API contract](docs/SYNUS-API.md): the contract between the hub, the web app and synus-link.
- [Deploy](docs/DEPLOY.md): hosting the hub, all environment variables, updates.
- [Google and GitHub OAuth](docs/GOOGLE-OAUTH.md): setting up connector sign-in.
- [Design system](docs/DESIGN-SYSTEM.md): before you touch the UI.
- [Agent updates](docs/AGENT-UPDATES.md): taking a new upstream release of the agent fork.
- [Connector catalog](connectors-catalog/README.md): how the catalog is kept and extended.

## Contributing

Contributions are very welcome, from typo fixes to new connectors and bot templates. Please read [CONTRIBUTING.md](CONTRIBUTING.md) for the ground rules and the checks to run before opening a pull request. In short: keep changes small, never put secrets in code, logs or errors, and update the docs you affect in the same pull request.

## Security

Synus handles model keys, logins and access to real servers, so we take security reports seriously. Please do not open a public issue for a vulnerability. See [SECURITY.md](SECURITY.md) for how to report one privately. The design notes on sealing, server setup and the node link are in [docs/SECURITY.md](docs/SECURITY.md).

## License

Synus is released under the [MIT License](LICENSE).

The Synus agent in `agent/` is a fork of **Hermes Agent**, which is also MIT licensed. Its original license and notices are kept in [agent/LICENSE](agent/LICENSE) and [agent/NOTICE](agent/NOTICE). Many thanks to the Hermes Agent authors and contributors.
