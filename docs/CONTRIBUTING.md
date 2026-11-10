# Contributing to Nexus

Thanks for helping. Nexus is a lightweight, single-VPS platform; changes should keep it that
way (no new infrastructure, no Redis, no external databases).

New here? Read [ONBOARDING.md](ONBOARDING.md) first for the tour and local setup.

## Scope rules (non-negotiable)

- Legitimate stack only: BYOK keys and resold wholesale API keys.
- No consumer-subscription proxying (CLIProxy) and no anti-ban / obfuscation layer. PRs adding
  either will be closed.
- Keep it lightweight: prefer the standard library and the dependencies already in
  `engine-go/go.mod`, `web-panel/package.json`, and `worker/requirements.txt`.

## Repository map

| Path | What | Toolchain |
| --- | --- | --- |
| `engine-go/` | nx-hub: HTTP API, WS sync, metered gateway, sub-agent DAG, SQLite store | Go 1.23 |
| `web-panel/` | SvelteKit + Tailwind panel (static build embedded into nx-hub) | Node 20 |
| `android-app/` | Kotlin + Jetpack Compose client | JDK 17, Gradle |
| `worker/` | `nx_worker`: outbound-only Python task runner (browser, code exec, cron) | Python 3.11 |
| `clients/python-sdk/` | `nexus_client` typed sync/async HTTP client | Python |
| `landing/` | Static marketing page (`index.html`, `styles.css`, `assets/`) | none |
| `docs/` | Architecture, API, security, deploy, design system, OpenAPI | Markdown |
| `scripts/` | `dev.sh`, `seed.sh`, `genkey.sh`, `backup.sh` | POSIX sh |

## The contracts package is the seam

`engine-go/internal/contracts/contracts.go` defines the shared domain types (`User`, `Thread`,
`Message`, `SyncEvent`, `Usage`, `APIKey`, `Chunk`, `ChatRequest`, `DAG`, `DAGNode`) and the
interfaces modules implement: `Store`, `Embedder`, `Gateway`, `Supervisor`, `Hub`.

Rules:

1. Modules under `engine-go/internal/` depend on `contracts`, never on each other's concrete
   packages. Wiring happens in `engine-go/cmd/nx-hub/main.go`.
2. Changing a type or interface in `contracts.go` is an API change. In the same PR, update
   `docs/API.md` and `docs/openapi.yaml`, and any consumer affected (`web-panel`, `android-app`,
   `clients/python-sdk`, `worker`).
3. Other components are anchored to `docs/API.md` and `contracts.go`. If you must assume
   something that is not written there, say so in the PR description and in a code comment.

## Local development

Prerequisites: Go 1.23 (cgo enabled, SQLite), Node 20, Python 3.11 for the worker, and `curl`.
`sqlite3` is optional (needed for `make backup`).

```sh
make dev     # scripts/dev.sh: engine (go run ./cmd/nx-hub) + Vite dev server
make seed    # demo user, credits, sample thread (needs the engine running)
make key     # print a fresh NX_MASTER_KEY
make build   # build web-panel, then engine-go into ./bin/nx-hub
make backup  # online SQLite backup of control.db and vaults
make docker  # docker build -t nexus:latest . (requires the root Dockerfile)
```

See ONBOARDING.md for details on ports and environment variables.

## Before opening a PR: run what CI runs

CI (`.github/workflows/ci.yml`) has independent jobs; reproduce them locally:

```sh
# engine-go
cd engine-go && test -z "$(gofmt -l .)" && go vet ./... && go build ./... && go test ./...

# web-panel
cd web-panel && npm ci && npm run check && npm run build

# worker
cd worker && pip install -r requirements.txt && pip install -e . \
  && python -m compileall -q nx_worker && ruff check . && pytest -q
```

The Android job is best-effort (`continue-on-error`) but please keep `./gradlew assembleDebug`
working if you touch `android-app/`.

## Coding conventions

### Go (`engine-go/`)
- `gofmt` clean, `go vet` clean. Errors are returned and wrapped with context
  (`fmt.Errorf("...: %w", err)`); no panics in request paths.
- Pass `context.Context` first; honor cancellation (gateway streams, supervisor goroutines).
- Keep new code behind the `contracts` interfaces; add tests next to the package (`*_test.go`).
- No new background services or external dependencies without discussion.

### Web panel (`web-panel/`)
- Svelte 5 + TypeScript, Tailwind. `npm run check` must pass.
- Follow `docs/DESIGN-SYSTEM.md` tokens and components; do not hand-roll colors or spacing.
- API shapes come from `docs/API.md`; do not invent fields.

### Worker (`worker/`)
- Python 3.11, type-annotated, `from __future__ import annotations`, ruff clean.
- Tools live in `nx_worker/tools/` (`browser.py`, `codeexec.py`, `cron.py`); skills in
  `nx_worker/skills.py` with examples in `worker/examples/`.
- Tests under `worker/tests/` drive async code with `asyncio.run` (no pytest-asyncio needed).
  Tests that need a real browser or network are marked `integration` and are skipped by
  default (`pytest -m integration` to run them).
- The worker connects outbound only and must stay that way. Browser navigation is subject to
  the SSRF rules in `docs/SECURITY.md` (section 4).

### Android (`android-app/`)
- Kotlin, Jetpack Compose; follow the design system tokens.

### Docs
- Be accurate to the code. If behavior changes, update the doc in the same PR.

## Security

Read [SECURITY.md](SECURITY.md) before touching auth, key storage, credit metering, the worker
browser tool, VPS provisioning, vault isolation, or sub-agent prompts. Never commit secrets:
`.env`, `.env.*` (except `.env.example`), `*.key`, `*.db`, and `launch.json` are git-ignored.
Report vulnerabilities privately to the maintainers rather than in a public issue.

## Commits and PRs

- Small, focused commits with imperative subjects ("Add credit refund on failed upstream").
- Describe what changed, why, how you tested it, and any assumptions or doc updates.
- One concern per PR; do not mix refactors with behavior changes.

## References

- [ARCHITECTURE.md](ARCHITECTURE.md) - design and module responsibilities
- [API.md](API.md) and [openapi.yaml](openapi.yaml) - HTTP/WS contract
- [SECURITY.md](SECURITY.md) - threat model and remediation order
- [DEPLOY.md](DEPLOY.md) - Coolify single-VPS deployment
- [DESIGN-SYSTEM.md](DESIGN-SYSTEM.md) - UI tokens and components
