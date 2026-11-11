# CI and release workflows

`ci.yml` runs on every push to `main`/`master` and on every pull request. Jobs are
independent (no `needs:`), so a failure in one component does not hide results from
the others.

| Job | Toolchain | Steps |
| --- | --- | --- |
| `engine-go` | Go from `engine-go/go.mod` | `gofmt -l`, `go vet ./...`, build `./cmd/synus-hub`, `go test -race ./...` (CGO, `-tags sqlite_fts5`) |
| `link` | Go from `link/go.mod` | `gofmt -l`, `go vet ./...`, `go test ./...` (CGO off) |
| `web-panel` | Node 20 | `npm ci`, `npm run check`, `npm run build`, then `test:unit` and `test:e2e` only if those scripts exist in `package.json` |
| `deploy-node-script` | none | `bash -n` and `shellcheck` on `deploy/node/install.sh` |
| `docker-hub` | buildx | Build `Dockerfile` (never pushed), GHA layer cache. Skipped when repo variable `SYNUS_CI_DOCKER=false` |

There is no release workflow. Releases are built by the hub image on each deploy (see
[DEPLOY.md](../../docs/DEPLOY.md), step 6): the agent bundle and the synus-link binaries are built
from the pushed commit, and the hub serves them to connected servers. CI only tests.

Notes
- Superseded runs on the same ref are cancelled via `concurrency` (CI only).
- Permissions are read-only by default.
- Actions are pinned to major versions.
- Commit `web-panel/package-lock.json` and `engine-go/go.sum` / `link/go.sum` to keep installs reproducible.
- Local equivalents: `cd engine-go && go vet ./... && go test ./...`, `cd link && go test ./...`, `cd web-panel && npm run check && npm run build`.
