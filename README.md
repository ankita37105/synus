# Synus

**Run your own AI agents and bots from your browser, on hardware you control.**

Synus is a self-hostable web app for running your own AI agents. Sign in, add a model key from the AI provider you like, and chat with an agent that can search the web, read pages, write files, use the apps you connect, and keep working on long goals by itself. It can run entirely on the Synus hub, or on your own Linux server through a small daemon called `synus-link`.

Bring your own model key. Keep your own data. Read every line of code.

> Status: in active development. Things move fast, and some docs lag behind the code. Issues and pull requests are welcome.

## What you can do with it

- **Chat with an agent.** It searches the web, reads pages, makes Word, PowerPoint, PDF and Excel files, and works with files and pictures you attach. You see every step and can stop a task at any time.
- **Build bots.** Give a bot its own rules, memory, connectors, schedule and main chat. Start from a gallery of templates (daily brief, inbox triage, research desk, release watcher and more) or describe the bot you want in chat.
- **Run missions.** Turn on **Keep working** and give a goal. The agent works in rounds, keeps notes on its progress, and carries on until the goal is done. You can still write to it mid-run.
- **Let bots work together.** Group channels with `@mentions`, bot-to-bot messages, helpers (subagents) and built-in loop limits.
- **Schedule routines.** Run a bot on a timer or from a webhook, with run history and test runs.
- **Connect apps.** Gmail, Google Calendar, Google Drive, GitHub and a catalog of 210 connectors. Actions that change something ask for your approval first.
- **Use your own server.** Connect a Linux VPS (Ubuntu or Debian) with one command. The agent runs there, keeps project files there, and updates itself with each release.
- **Keep secrets safe.** Model keys, API keys and website logins live in an encrypted vault. A key can be **Locked to my server**, so it is encrypted in your browser and only your server can open it.
- **Pick models automatically.** The **Auto** model chooses a good model from your keys for each message and quietly fails over to another one when a provider has trouble.
- **Self-host the whole thing.** One Go binary, one container, one volume. SQLite by default, Postgres when you need it.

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
