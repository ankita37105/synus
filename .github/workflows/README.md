# CI workflows

`ci.yml` runs on every push to `main`/`master` and on every pull request. Jobs are
independent (no `needs:`), so a failure in one component does not hide results from
the others, and each job fails fast on its first failing step.

| Job | Toolchain | Steps |
| --- | --- | --- |
| `engine-go` | Go 1.23 | `gofmt -l`, `go vet ./...`, `go build ./...`, `go test ./...` |
| `web-panel` | Node 20 | `npm ci` (falls back to `npm install` without a lockfile), `npm run check` (svelte-check), `npm run build` |
| `worker` | Python 3.11 | `pip install -r requirements.txt` + editable install, `compileall`, `ruff check`, `pytest` when tests exist |
| `android` | JDK 17 + Android SDK + Gradle 8.9 | `assembleDebug` (uses `./gradlew` if committed, otherwise installed Gradle). Marked `continue-on-error`, so it is best-effort and never blocks merges. |

Notes
- Superseded runs on the same ref are cancelled via `concurrency`.
- Permissions are read-only (`contents: read`).
- Commit `web-panel/package-lock.json` and `engine-go/go.sum` to get reproducible installs and dependency caching.
- To run locally: `cd engine-go && go vet ./... && go test ./...`, `cd web-panel && npm run check && npm run build`, `cd worker && pip install -e . && ruff check .`.
