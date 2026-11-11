# internal/store/pg â€” PostgreSQL store

Postgres implementation (pgvector optional) of `contracts.Store` (users, agent profiles,
threads, messages, sync events, RAG memory, nodes, secrets, tasks, schedules,
rules) plus an `audit_log`. It mirrors the semantics of the SQLite store in
`internal/store`, with the per-user `vault.db` files collapsed into `user_id`
columns.

## Enable it

No build tag is needed: the package always builds, and `cmd/synus-hub` picks
Postgres at runtime when `SYNUS_DATABASE_URL` (or `DATABASE_URL`) is set, else
SQLite in `SYNUS_DATA_DIR`. Startup calls:

```go
st, err := pg.Open(ctx, url, pg.WithRiverMigrations())
```

`DATABASE_URL` is a standard libpq/pgx URL, e.g.
`postgres://synus:***@postgres:5432/synus?sslmode=disable`.
`Open` connects, applies pending goose migrations under a Postgres advisory
lock (safe with several hub replicas), applies River's migrations, and enables
pgvector semantic search if available (see below). `*pg.Store` also exposes `Pool()` for the River client and
`LogAudit()` for the audit trail (not part of `contracts.Store`).

Background jobs (install queue, stale-node and join-token sweeps) run on River in
this mode; see `internal/jobs`.

## Database setup (Coolify)

- Create a Coolify **PostgreSQL** resource using the image
  **`pgvector/pgvector:pg18`** (pgvector >= 0.8 is needed for filtered HNSW
  queries; older versions still work but fall back to plain HNSW scans).
- **pgvector is optional.** On every `Open` the hub checks
  `pg_available_extensions`; if `vector` (>= 0.7) is available it runs
  `CREATE EXTENSION IF NOT EXISTS vector`, adds `memory_chunks.embedding
  halfvec(384)` and the HNSW index (idempotent, under an advisory lock). If the
  server lacks pgvector, or the role may not create the extension, the hub logs
  once `pgvector not available — semantic search disabled, full-text only` and
  runs normally: chunks are stored FTS-only and `HybridSearch` ranks by full
  text alone.
- **To enable semantic search:** switch the Coolify Postgres image to
  `pgvector/pgvector:pg18` and restart the hub (data is kept; existing chunks
  have no embedding until re-embedded). If the app role is not allowed to
  create extensions, run once as a superuser in the target database:

  ```sql
  CREATE EXTENSION IF NOT EXISTS vector;
  ```

  The next hub start adds the column and index automatically.
- Use the Coolify **internal** connection URL for the hub (same network), keep
  the public port closed once setup is done.

## Migrations

Embedded goose SQL in `migrations/`:

| File | Contents |
|---|---|
| `001_init.sql` | users, agent_profiles, user_counters, threads, messages, sync_events |
| `002_memory.sql` | memory_chunks (generated `tsvector 'simple'`), GIN, `(user_id, thread_id)` btree |
| `003_nodes_secrets.sql` | nodes, node_tokens (sha256 hash), join_tokens, secrets, secret_nodes (state), secret_sealed (ciphertext), secret_deletes (unacked delete_secret) |
| `004_tasks_schedules_rules_audit.sql` | tasks, schedules, rules, audit_log |
| `005_accounts_admin.sql` | sessions, user_flags, admin_meta, announcements |
| `006_projects.sql` | projects (unique `(user_id, slug)`), `threads.project_id`, task columns `project_id`, `parent_task_id`, `model_secret_id`, `prompt`, `summary` |

The `embedding halfvec(384)` column and HNSW index (m=16, ef_construction=64) are
not in SQL migrations; `vector.go` adds them on Open when pgvector exists.

Add new files as `007_*.sql`, `-- +goose Up` / `-- +goose Down`; never edit an applied file.

**River tables** are versioned by River itself, not goose. Either let `Open`
apply them (`pg.WithRiverMigrations()` / `pg.MigrateRiver(ctx, pool)`), or use
the CLI:

```sh
go install github.com/riverqueue/river/cmd/river@latest
river migrate-up --database-url "$DATABASE_URL"
```

## Design notes

- **Tenancy**: every query filters by `user_id`. Vault tables are keyed
  `(user_id, id)`; node/secret children use composite FKs `(x_id, user_id)` so a
  cross-tenant link is impossible even through a bug. Foreign-key or
  unknown-owner failures map to `contracts.ErrNotFound`.
- **Sync cursor**: `AppendEvent` does `UPDATE user_counters SET last_seq = last_seq + 1 ... RETURNING`
  and inserts the event in the same transaction. The row lock serialises one
  user's appends, so seq ids are gap-free and commit-ordered. Deleting threads
  never rewinds the counter. `payload` is `text`, so replay is byte-exact.
- **Secrets**: `secret_nodes` holds delivery state only; the per-node
  ciphertext lives in `secret_sealed` and is `DELETE`d on ack (also on a failed
  ack, and on node key rotation / node delete / secret delete via cascade).
- **Hybrid search**: one statement, inside a read-only transaction that sets
  `hnsw.ef_search = 64` and `hnsw.iterative_scan = relaxed_order`
  (`set_config(..., true)`, i.e. `SET LOCAL`). Vector half = cosine HNSW top-N
  (materialised and re-sorted so relaxed ordering is exact again), keyword half =
  `websearch_to_tsquery('simple', q)` ranked by `ts_rank_cd`, fused with RRF
  `sum 1/(60 + pos)` (0-based pos, same as the SQLite store). N = max(20, k).
  Differences from SQLite: cosine instead of L2 distance, and
  `websearch_to_tsquery` is AND-by-default (use `or` in a query for OR), where
  SQLite OR-ed all terms. A blank query or missing embedding drops that half.
- **Errors**: `contracts.ErrNotFound`, `ErrInvalidTransition`, `ErrTokenInvalid`
  as in SQLite. Unique violations return `contracts.ErrConflict` (alias `pg.ErrConflict`); a duplicate email
  returns `pg.ErrEmailTaken` (which also satisfies `ErrConflict`). An invalid
  user id returns `pg.ErrInvalidUserID`. The driver error stays reachable via
  `errors.As(err, &*pgconn.PgError)`.
- Chunks with a NULL embedding are keyword-searchable only. Embeddings must be
  exactly 384 dims.
- `sync_events` and `audit_log` are append-only and grow without bound. Plan a
  retention job (River periodic job) once volume matters.

## Tests

```sh
go test ./internal/store/pg/                       # unit tests only (integration skipped)
SYNUS_TEST_DATABASE_URL='postgres://postgres:pw@localhost:5432/synus_test' \
  go test -count=1 ./internal/store/pg/            # + integration
```

Integration tests create a throw-away schema per test (`search_path=<schema>,public`)
and drop it afterwards; the role needs `CREATE` on the database and pgvector is
used if installable in `public`; otherwise vector assertions are skipped.

## Backups

- Coolify: enable **scheduled backups** on the Postgres resource and attach an
  S3 destination (Cloudflare R2 / Backblaze B2) under *Storage*. Daily dumps
  with 7-30 days retention is a reasonable start; do a test restore into a
  scratch database after the first run and after each major migration.
- Manual logical backup / restore:

  ```sh
  pg_dump --format=custom --no-owner "$DATABASE_URL" > synus-$(date +%F).dump
  pg_restore --clean --if-exists --no-owner -d "$TARGET_URL" synus-2026-01-01.dump
  ```

  If the source had pgvector, restore into an image that has it (same major
  version) and `CREATE EXTENSION vector` before `pg_restore`.
- Lower RPO than daily needs WAL archiving (pgBackRest / wal-g to the same
  bucket); a plain Coolify dump gives you RPO = backup interval.
- HNSW indexes are rebuilt on restore, which can take a while for large
  `memory_chunks`; budget for it in the RTO.
