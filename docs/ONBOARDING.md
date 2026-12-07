# Onboarding: working on Synus

This guide is for a new developer. It assumes Windows 11 and no Docker. Docker is only used on the server (see DEPLOY.md).

## 1. What Synus is

Synus is a free platform. A user signs up on the web, adds their own model key, connects a VPS they own, and chats with an agent in the browser. The agent runs 24/7 on the user's VPS.

The hub is only the control point. It relays messages and events. Model keys and website logins are encrypted in the browser, and only the user's VPS can open them.

Read these in order:

1. [ARCHITECTURE.md](ARCHITECTURE.md): the parts and how they talk.
2. [SYNUS-API.md](SYNUS-API.md): the contract. It wins over any other doc.
3. [SECURITY.md](SECURITY.md): read before touching keys, logins, auth, setup over SSH, the node link, or the installer.
4. [DESIGN-SYSTEM.md](DESIGN-SYSTEM.md): read before UI work.
5. [DEPLOY.md](DEPLOY.md): only if you touch deployment.
6. [CONTRIBUTING.md](CONTRIBUTING.md): rules and checks before a pull request.

## 2. Repo map

```
<repo>/
  engine-go/            the hub (Go). Entry point: cmd/synus-hub
    cmd/synus-hub/      main.go reads config from env. wire.go builds the modules.
    internal/
      httpapi/          REST routes, auth, chats, nodes, secrets, install.sh and bundle serving
      sync/             live sync over WebSocket, with seq_id replay
      linkhub/          hub side of the node link (the connection synus-link opens)
      provision/        SSH setup flow, address checks, output redaction
      store/            SQLite: control.db and per-user vaults
      store/pg/         Postgres: SQL migrations only (coming). No Go store yet.
      contracts/        shared types and interfaces
      wire/             JSON shapes for the contract objects
      embed/            local embeddings (ONNX optional, simple fallback)
      envcfg/           reads SYNUS_* variables, falls back to NX_*
  web-panel/            the web app (SvelteKit + Svelte 5 + Tailwind)
    src/routes/         pages: /, /login, /signup, /onboarding, /chat, /activity,
                        /scheduled, /servers, /settings/{models,env,permissions,account}
    src/lib/            components, API client, live sync, crypto/seal.ts, styles/tokens.css
  link/                 synus-link: the daemon that runs on each VPS (Go)
  deploy/node/          install.sh and uninstall.sh for a VPS
  archive/              the frozen Android app. Not built.
  landing/              static landing page
  scripts/              dev.sh, seed.sh, backup.sh, genkey.sh (POSIX sh)
  docs/                 these docs
  .github/workflows/    CI for the hub and the web app
  agent/                Synus Agent, our fork of Hermes Agent (MIT), as a git subtree
  Dockerfile            the hub image (Coolify builds this)
  Makefile              make targets (POSIX shell)
```

The agent (Synus Agent, our fork of Hermes Agent, MIT) lives in `agent/`. It is a squashed git subtree of upstream plus our changes. Build the agent bundle from there. To take a new upstream release, see [AGENT-UPDATES.md](AGENT-UPDATES.md).

## 3. Set up Windows

Install these once.

| Tool | Why | Check |
| --- | --- | --- |
| Go 1.23 or newer | Builds the hub and synus-link | `go version` |
| A C compiler, WinLibs (MinGW-w64) | SQLite needs cgo (`CGO_ENABLED=1`) | `gcc --version` |
| Node.js 20 | The web app | `node -v` |
| Git for Windows | Gives you Git Bash, which runs the `.sh` scripts and `openssl` | `git --version` |
| WSL with Ubuntu | Runs the agent's Python tests (the agent is Linux first) | `wsl -l -v` |

Notes:

- Install WinLibs (a 64-bit build with the UCRT runtime) and add its `bin` folder to your `PATH`. Then open a new terminal.
- Check cgo is on: `go env CGO_ENABLED` should print `1`. If it prints `0`, run `go env -w CGO_ENABLED=1`.
- Every Go build and test needs the `sqlite_fts5` tag. Without it, the vault code fails with a clear message.
- You do not need `make` on Windows. The commands below do the same job.

## 4. Run the hub on Windows

Open PowerShell. `<repo>` below means your checkout folder. Create a secret once, in Git Bash, and copy the output:

```sh
openssl rand -base64 32
```

Then start the hub:

```powershell
cd <repo>\engine-go
$env:CGO_ENABLED = "1"
$env:SYNUS_TOKEN_SECRET = "<paste the output here>"
$env:SYNUS_DATA_DIR = "<repo>\.dev-data"
$env:SYNUS_INSTALL_SCRIPT = "..\deploy\node\install.sh"
go run -tags sqlite_fts5 ./cmd/synus-hub
```

The hub listens on `http://localhost:8642`. Check it from a second terminal. Use `curl.exe`, because in PowerShell `curl` is an alias for another command:

```powershell
curl.exe http://localhost:8642/api/health
```

Notes:

- `SYNUS_INSTALL_SCRIPT` is needed because the hub looks for `deploy/node/install.sh` relative to the folder it runs in.
- `.dev-data/` is git-ignored.
- Adding a real VPS needs a public HTTPS address for the hub, so a local hub cannot onboard a real server. Use the test cases in section 6 instead.

## 5. Run the web app

In a second PowerShell window:

```powershell
cd <repo>\web-panel
npm install
npm run dev
```

Open `http://localhost:5173`. The dev server sends `/api` calls to `localhost:8642`. If your hub runs elsewhere, put `SYNUS_HUB=http://localhost:8080` (or your address) in `web-panel/.env`.

**No hub at all?** Run `npm run dev:mock`. It starts an in-browser fake hub, so you can work on screens without Go.

**Port warning:** `scripts/dev.sh` (used by `make dev`) starts the hub on `:8080` by default, but the web app proxies to `:8642`. Before you run `make dev`, set `SYNUS_ADDR=:8642`, or change `SYNUS_HUB` as above.

### Demo user

With the hub running, from Git Bash:

```sh
SYNUS_API=http://localhost:8642 sh scripts/seed.sh
```

This creates a local demo user (the credentials are in `scripts/seed.sh`), names the agent, and adds a sample thread. The script defaults to port 8080, so `SYNUS_API` is needed.

### The web app inside the hub

The hub serves the built web app at `/` only if you copy a build into `engine-go/internal/httpapi/webdist/`. The Dockerfile does this on the server. For day-to-day work, use `npm run dev` on port 5173.

## 6. What you can test without a VPS

| What | How | Needs |
| --- | --- | --- |
| Sign up, log in, onboarding screens | Web app + hub | Section 4 and 5 |
| Screens with fake data | `npm run dev:mock` | Nothing else |
| Sealed secrets, node link, chat events, approvals | Hub end-to-end tests (`engine-go/internal/httpapi/e2e_test.go`), which run a fake node | Go |
| SSH setup flow | Hub tests with a fake SSH server (`sshfake_test.go`) | Go |
| synus-link on Windows | `link/` tests. The system-info code is stubbed off Linux, so they run on Windows. | Go |
| A real agent | Run the agent in WSL. Its API listens on `127.0.0.1`. | WSL |
| Full install on a real VPS | Needs the public HTTPS hub (Coolify) | DEPLOY.md |

## 7. Work on the agent (`agent/`)

- Do agent work in WSL (Ubuntu), not in Windows Python. Use a clone of this repo in the WSL home folder (faster than `/mnt/c`), or the Windows checkout under `/mnt/c/`. Commands below run inside `agent/`.
- Run the Synus tests:

  ```sh
  cd agent && scripts/run_tests.sh tests/synus/
  ```

  These cover the brand-leak check and the persona fallback.
- Keep upstream edits small. Mark each one with a `# SYNUS:` comment. Do not rename Python packages.
- Brand strings live in `synus_brand.py`. Persona, skills and the capability guide live in `overlay/`.
- Build a bundle with `bash scripts/synus/build_bundle.sh --out ./dist` (inside `agent/`; `agent/dist/` is git-ignored). See DEPLOY.md step 6.

## 8. Where to start

- Fix a doc that does not match the code. This is a good first change.
- Add a test for an existing endpoint in `engine-go/internal/httpapi/`.
- Add a screen piece in `web-panel/src/lib/components/`, using the colors and sizes from `tokens.css`.
- Add a skill in `agent/overlay/skills/`.

Before opening a pull request, read [CONTRIBUTING.md](CONTRIBUTING.md) and run its checks.
