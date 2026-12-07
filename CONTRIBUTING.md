# Contributing to Synus

Thanks for your interest in Synus. Synus is kept small on purpose, so please keep changes simple and focused.

By taking part you agree to follow our [Code of Conduct](CODE_OF_CONDUCT.md).

## Repo layout

| Folder | What it is |
| --- | --- |
| `engine-go/` | The hub (Go). Entry point is `cmd/synus-hub`. |
| `web-panel/` | The web app (SvelteKit, Svelte 5, TypeScript). |
| `link/` | `synus-link`, the daemon that runs on each VPS (Go). |
| `agent/` | Synus Agent, a fork of Hermes Agent (Python). |
| `deploy/node/` | The VPS installer scripts. |
| `docs/` | Architecture, API contract, security and deploy docs. |

## Setup

You need Go 1.23 or newer, a C compiler (SQLite needs cgo), Node.js 20, and Git. For the agent's Python tests on Windows, use WSL.

### Hub (Go)

Every Go build and test of the hub needs `CGO_ENABLED=1` and the `sqlite_fts5` build tag.

```sh
cd engine-go
export CGO_ENABLED=1
export SYNUS_TOKEN_SECRET="$(openssl rand -base64 32)"
export SYNUS_DATA_DIR="../.dev-data"
export SYNUS_INSTALL_SCRIPT="../deploy/node/install.sh"
go run -tags sqlite_fts5 ./cmd/synus-hub
```

The hub listens on `http://localhost:8642`. Check it with `curl http://localhost:8642/api/health`.

### Web app

```sh
cd web-panel
npm install
npm run dev
```

Open `http://localhost:5173`. The dev server proxies `/api` to the hub on port 8642. No hub? Run `npm run dev:mock` for an in-browser fake hub.

### synus-link

```sh
cd link
go build ./...
```

### Agent

The agent is Linux first. Run its tests on Linux, macOS or WSL:

```sh
cd agent
scripts/run_tests.sh tests/synus/
```

## Running tests

Run the checks for the part you changed before you open a pull request. CI runs the same checks.

| Part | Commands (run in the folder) |
| --- | --- |
| Hub, `engine-go/` | `gofmt -l .` (must print nothing), `go vet -tags sqlite_fts5 ./...`, `go test -tags sqlite_fts5 -race -count=1 ./...` (with `CGO_ENABLED=1`) |
| Web app, `web-panel/` | `npm ci`, `npm run check`, `npm run build` |
| synus-link, `link/` | `gofmt -l .` (must print nothing), `go vet ./...`, `go test ./...` |
| Agent, `agent/` | `scripts/run_tests.sh tests/synus/` |
| Installer, `deploy/node/` | `bash -n install.sh` (and `shellcheck` if you have it) |

If you have `make`, `make test` and `make vet` run the hub checks with the right flags.

## Branch and pull request flow

1. Fork the repository on GitHub.
2. Create a branch from `main` in your fork, for example `fix-login-error`.
3. Make your change. Keep it to one concern. Do not mix refactors with behavior changes.
4. Run the checks above.
5. Push the branch to your fork and open a pull request against `main`.
6. In the description, say what changed, why, how you tested it, and which docs you updated.

If you change behavior, update the docs in the same pull request. The API contract is `docs/SYNUS-API.md`, so change it together with any code that changes the API.

For larger changes, or anything that adds new infrastructure, please open an issue first so we can agree on the approach.

## Commit style

- Keep commits small.
- Use a short imperative subject, for example `Add host key check to setup`.
- Add a body when the reason is not obvious.

## Never commit secrets

- Do not commit API keys, tokens, passwords, private keys or database files.
- `.env` files, `*.key`, `*.db`, `*.secret` and `.dev-data/` are git-ignored. Keep it that way.
- Put real values in your own local `.env`. If you add a new setting, add a placeholder to `.env.example` and never a real value.
- Do not put secrets in logs, events or error messages.
- Check `git diff --staged` before you commit.

## Security issues

Do not open a public issue for a vulnerability. Open a private GitHub security advisory on this repository, or contact the maintainers through GitHub.

## More detail

[docs/CONTRIBUTING.md](docs/CONTRIBUTING.md) has deeper notes: code conventions for each module, the ground rules, and known gaps in testing. [docs/ONBOARDING.md](docs/ONBOARDING.md) has the full repo map and local setup.
