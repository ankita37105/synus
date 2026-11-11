# Contributing to Synus

Status: current as of 2026-11-11.

Thanks for helping. Synus is kept small on purpose. Keep changes simple.

New here? Read [ONBOARDING.md](ONBOARDING.md) first. It covers the repo map and Windows setup.

## Ground rules

1. **Keep it light.** Do not add new infrastructure (no Redis, no new database server, no queue system) without agreeing it first.
2. **Postgres and Valkey are not live.** Do not add calls to them to the running code until the owner says the server is ready. Their migrations are in `engine-go/internal/store/pg/migrations/`, and they are not run yet.
3. **Secrets never go in git, logs, events or error messages.** The `.gitignore` covers `.env`, `.env.*` (except `.env.example`), `*.key`, `*.db`, `*.secret` and `.dev-data/`. Check that a secret is not in a file before you commit.
4. **Sealed means sealed.** Do not add code that reads plain-text user secrets on the hub.
5. **The contract is SYNUS-API.md.** Change it in the same pull request as the code that changes behavior.
6. **Docs are part of the change.** Update the docs you affect in the same pull request.
7. **Read SECURITY.md** before you touch sealing, SSH setup, auth, sessions, the node link, or the installer.

## What to run before a pull request

CI (`.github/workflows/ci.yml`) runs the hub, synus-link, the web app, the installer check and the agent's Synus tests. Run the same checks locally.

| Module | Commands | Folder |
| --- | --- | --- |
| Hub (Go) | `gofmt -l .` (must print nothing), `go vet -tags sqlite_fts5 ./...`, `go build -tags sqlite_fts5 ./...`, `go test -tags sqlite_fts5 -race -count=1 ./...` | `engine-go/` |
| Web app | `npm ci` (or `npm install`), `npm run check`, `npm run build` | `web-panel/` |
| synus-link | `gofmt -l .` (must print nothing), `go vet ./...`, `go test ./...` | `link/` |
| Installer | `bash -n install.sh` (syntax check). Run `shellcheck` too if you have it. | `deploy/node/` |
| Agent fork | `scripts/run_tests.sh tests/synus/` for Synus tests. Run the upstream suite for the code you touched. | `agent/` (WSL) |
| Agent bundle | `bash scripts/synus/build_bundle.sh --out ./dist`. Run after changing packaging. | `agent/` (WSL or Git Bash) |

Notes:

- On Windows, `-race` needs cgo. Set `CGO_ENABLED=1`. See ONBOARDING.md section 3.
- Go tests need `-tags sqlite_fts5`. Without it the vault tests fail with a clear message.
- Known gaps in checks (see section "Testing gaps" below): link tests are not in CI. The web app's unit tests have no runner.

## Conventions

### Hub (`engine-go/`)

- `gofmt` and `go vet` clean.
- Wrap errors with context: `fmt.Errorf("...: %w", err)`.
- Pass `context.Context` first to functions that do I/O, and honour cancellation.
- Scope every store call by the user ID from the verified token. Never take a user ID from a request body or query string.
- Do not log request bodies for auth, secrets, or nodes. Redact anything that looks like a key or token.
- Keep tests next to the code (`*_test.go`).
- Read configuration through `envcfg.Get("SYNUS_...")`. Document every new variable in DEPLOY.md.
- Keep module dependencies behind the interfaces in `internal/contracts` where you can.

### Web app (`web-panel/`)

- Svelte 5 and TypeScript. `npm run check` must pass.
- Colours, radii, fonts and motion come from `src/lib/styles/tokens.css`. See DESIGN-SYSTEM.md. No hard-coded colours.
- Request and response shapes come from SYNUS-API.md. Do not invent fields.
- Show the server's error message in plain language.
- The browser sealing code is in `src/lib/crypto/seal.ts`. Changes there need a security review (SECURITY.md section 4.1).

### synus-link (`link/`)

- Standard library first. Use only the dependencies already in `go.mod`.
- Log frame types, IDs and labels. Never log values.
- Changing a frame means changing three places together: the table in SYNUS-API.md, `link/internal/link/protocol.go`, and `engine-go/internal/wire/wire.go`.

### Installer (`deploy/node/`)

- Use `set -euo pipefail`.
- Never pass a token on the command line, because `ps` shows it. Use an environment variable or stdin.
- Keep sudo rules narrow. A new sudo rule needs a written reason in the pull request.
- The installer must keep refusing to finish if the agent API is not on 127.0.0.1.

### Agent fork (`agent/`)

- `agent/` is a squashed git subtree of Hermes Agent. Take upstream releases only as described in [AGENT-UPDATES.md](AGENT-UPDATES.md).

- Mark every change to an upstream file with `# SYNUS:`.
- Do not rename Python packages. That keeps upstream merges possible.
- Brand strings go in `synus_brand.py`. Persona and skills go in `overlay/`.
- Never put secrets in overlay files.
- Skill descriptions stay under about 150 characters. A skill's name must match its folder name.

### Docs

- Plain English. Short sentences. One idea per paragraph.
- Say what is built and what is coming. Never describe a planned feature as built.
- If you change behaviour, update the doc in the same change.

## Testing gaps (known)

- Postgres and Valkey code is not run. It is not wired into the hub.
- There is no live VPS test in CI. The real VPS test is manual (see DEPLOY.md step 8).
- `web-panel/tests/unit/` has tests, but `package.json` has no test script and no test runner. They do not run today.
- CI runs only the agent's Synus tests (`agent/tests/synus`), not the full upstream suite. Run the upstream tests for code you touch by hand.

## Commits and pull requests

- Keep commits small. Use an imperative subject, for example "Add host key check to setup".
- Describe what changed, why, how you tested it, and which docs you updated.
- One concern per pull request. Do not mix refactors with behaviour changes.

## Security reports

Report vulnerabilities privately to the project owner. Do not open a public issue.

## References

- [ARCHITECTURE.md](ARCHITECTURE.md): parts, data flows, storage, ports
- [SYNUS-API.md](SYNUS-API.md): the API contract
- [API.md](API.md): quick rules and how to run the hub
- [SECURITY.md](SECURITY.md): controls, limits, planned fixes
- [DEPLOY.md](DEPLOY.md): Coolify setup and agent releases
- [DESIGN-SYSTEM.md](DESIGN-SYSTEM.md): tokens and components
- [ONBOARDING.md](ONBOARDING.md): repo map and local setup
