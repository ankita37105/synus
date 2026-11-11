# TODO: Postgres implementation of `accountstore.Store`

`internal/store/admin.go` implements `github.com/synus/hub/internal/httpapi/accountstore.Store`
for SQLite. `httpapi.New` type-asserts `Deps.Store` to that interface (or uses `Deps.Accounts`).
If the Postgres store (`internal/store/pg`) does not implement it, the hub falls back to
**stateless tokens with no revocation, no suspension and no admin console** (logged at startup),
so pg must implement it before it is used in production.

## Schema (migration)

```sql
CREATE TABLE sessions(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_agent TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL,
  last_seen  TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_sessions_user ON sessions(user_id, last_seen DESC);

CREATE TABLE user_flags(
  user_id      TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  is_admin     BOOLEAN NOT NULL DEFAULT false,
  suspended_at TIMESTAMPTZ            -- NULL = not suspended
);

CREATE TABLE admin_meta(k TEXT PRIMARY KEY, v TEXT NOT NULL);

CREATE TABLE announcements(
  id         TEXT PRIMARY KEY,
  title      TEXT NOT NULL,
  body       TEXT NOT NULL,
  level      TEXT NOT NULL CHECK (level IN ('info','warn')),
  active     BOOLEAN NOT NULL DEFAULT true,
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);
```

## Method notes (mirror admin.go semantics exactly)

- `CreateSession(s, maxPerUser, expiredBefore)`: one tx: insert; delete the user's rows with
  `created_at < expiredBefore`; keep only the `maxPerUser` newest by `last_seen DESC, created_at DESC`.
- `LookupSession(id)`: `sessions JOIN users LEFT JOIN user_flags`; `ErrNotFound` when the session
  or user is gone. Return `Flags{IsAdmin, Suspended: suspended_at IS NOT NULL}`. Hot path (every
  authenticated request): keep it one indexed query.
- `TouchSession`, `ListSessions` (last_seen DESC), `DeleteSession(userID, id)` (`ErrNotFound` when
  0 rows; must be scoped by user_id), `DeleteUserSessions(userID, exceptID)` returns rows deleted.
- `PasswordHash` / `SetPasswordHash`: `ErrNotFound` when no user.
- `DeleteUserData(userID)`: one tx deleting everything the user owns (nodes, join tokens, secrets +
  per-node sealed rows + pending deletes, tasks, schedules, rules, agent profile, threads,
  messages, chunks, sync events, counters, sessions, flags, audit rows if any), then the user.
  `ErrNotFound` when no user. In pg the vault lives in shared tables, so no file removal; make sure
  every `user_id` table is covered (SQLite version also sweeps any table with a `user_id` column).
- `BootstrapAdmin()`: one tx, `SELECT ... FOR UPDATE` on `admin_meta` (or `INSERT ... ON CONFLICT
  DO NOTHING` on the marker and check rows affected): if no `admin_bootstrapped` marker, set
  `is_admin` on the oldest user (`ORDER BY created_at, id`) and insert the marker. Never promote twice.
- `SetSuspended(userID, bool)`: upsert `suspended_at = now()` / `NULL`; `ErrNotFound` when no user.
- `AdminStats(since)`: users, suspended users, nodes total, nodes with `status='online'`, tasks with
  `started_at >= since`.
- `AdminListUsers(q, limit, offset)`: `lower(email) LIKE $1 ESCAPE '\' OR lower(name) LIKE $1`
  with `%`, `_`, `\` escaped in `q`; newest first; also return the total match count; `Nodes` =
  count of the user's nodes. `AdminGetUser(id)` same row shape, `ErrNotFound`.
- Announcements: `ListAnnouncements(activeOnly)` newest first; `UpdateAnnouncement` applies non-nil
  fields + `updated_at`, `ErrNotFound`; `DeleteAnnouncement` `ErrNotFound`.

Add `var _ accountstore.Store = (*Store)(nil)` in pg and run `go test ./internal/httpapi/...`
against it (the account/admin tests in `account_security_test.go` use `store.New`; parametrize
them over pg once a test database is available).
