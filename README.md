# Synus

Synus is a **free** web app for running your own AI agent. Sign in from your browser, add your own model key from an AI provider, and chat with the agent. It can search the web, read pages, make Word, PDF and Excel files, and work with accounts you connect, such as Gmail, Google Calendar, Google Drive and GitHub. The connector catalog lists 210 apps and services.

There are two ways to run it:

- **On Synus.** Add a model key and start chatting. No server needed.
- **On your own server.** Connect a Linux VPS you own (Ubuntu or Debian). The agent works there, and you can lock your keys to that machine.

**Privacy in short.** A key set to *Use on Synus* is stored encrypted on Synus and unlocked only in memory to run your requests. A key set to *Locked to my server* is encrypted in your browser, so only your server can unlock it, and Synus cannot read it. Sign-in tokens for connectors stay on Synus, and your servers reach connectors through Synus.

Status: in active development. Connected servers update themselves with each new release.

## Repo map

```
engine-go/           The hub (Go). Accounts, chats, live sync, model keys, connectors, files,
                     the built-in agent ("Synus cloud") and the store (SQLite, or Postgres when
                     DATABASE_URL is set). Binary: cmd/synus-hub. Module: github.com/synus/hub.
web-panel/           The web app (SvelteKit): chat, onboarding, servers, connectors, permissions.
link/                synus-link: the small daemon on your server that talks to the hub and runs the agent.
agent/               The Synus agent that runs on servers. A fork of Hermes Agent, plus Synus overlays
                     and the bundle build script (agent/scripts/synus/).
connectors-catalog/  catalog.json: the 210 connectors Synus offers. unverified.json: candidates awaiting review.
deploy/node/         Install and uninstall scripts for servers.
landing/             Static landing page, privacy policy and terms.
docs/                Help guides for users (docs/help/) and design docs for developers.
scripts/             Dev, seed, backup and key helper scripts, called from the Makefile.
archive/             Frozen code, not built (the old Android app).
Dockerfile           Builds the hub image.
Makefile             dev, build, test, vet, seed, backup, docker, key.
```

## Dev

```bash
cd engine-go && CGO_ENABLED=1 go run -tags sqlite_fts5 ./cmd/synus-hub   # hub on :8642
cd web-panel && npm install && npm run dev
```

Required env: `SYNUS_TOKEN_SECRET` (at least 32 bytes, base64). Keys stored on Synus and connector tokens are encrypted with `SYNUS_MASTER_KEY`. See [docs/DEPLOY.md](docs/DEPLOY.md) for the full list. The old `NX_*` variable names still work as a fallback but log a deprecation line.

```bash
make test    # go test -race with the sqlite_fts5 tag
make seed    # demo user + sample thread against a running hub
```

## Docs

- [docs/help](docs/help/README.md): guides for people using Synus (getting started, model keys, connectors, servers, projects, files and tools, troubleshooting).
- [docs/SYNUS-API.md](docs/SYNUS-API.md): the API contract shared by the hub, the web app and synus-link.
- [docs/DEPLOY.md](docs/DEPLOY.md): deploying the hub.
- [docs/GOOGLE-OAUTH.md](docs/GOOGLE-OAUTH.md): setting up Google and GitHub sign-in for connectors.
- [connectors-catalog/README.md](connectors-catalog/README.md): how the connector catalog is kept and extended.
- [docs/AGENT-UPDATES.md](docs/AGENT-UPDATES.md): taking a new release of the agent fork (for developers).
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/SECURITY.md](docs/SECURITY.md): being revised for Synus.

## Credits

The Synus agent is a fork of Hermes Agent (MIT licence).
