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

`release-link.yml` builds `synus-link` for linux amd64 and arm64.

- Trigger: tag push `link-v*`, or manual dispatch with a `version` input.
- Build: `-trimpath -ldflags "-s -w -X github.com/synus/link/internal/config.Version=<version>"`.
- Output: `synus-link-linux-{amd64,arm64}` plus `.sha256` files (`sha256sum` format).
- Tag pushes create or update a GitHub Release with those assets. Manual runs upload workflow artifacts only.
- Feed the outputs to `scripts/release/publish_bundle.sh` on the hub host, which writes them into `SYNUS_BUNDLE_DIR` in the layout the hub serves.

Notes
- Superseded runs on the same ref are cancelled via `concurrency` (CI only).
- Permissions are read-only by default; only the release job gets `contents: write`.
- Actions are pinned to major versions.
- Commit `web-panel/package-lock.json` and `engine-go/go.sum` / `link/go.sum` to keep installs reproducible.
- Local equivalents: `cd engine-go && go vet ./... && go test ./...`, `cd link && go test ./...`, `cd web-panel && npm run check && npm run build`.
