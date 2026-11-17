# Postgres `accountstore.Store`: DONE (kept for reference)

`internal/store/pg/accounts.go` now implements `httpapi/accountstore.Store`
(`var _ accountstore.Store = (*Store)(nil)`), backed by migration 005
(`sessions`, `user_flags`, `admin_meta`, `announcements`). This file used to be the
to-do list for that work.

Still open:

- `internal/store/pg/accounts_integration_test.go` covers the contract, but it has only been
  compiled, never run against a real Postgres (set `SYNUS_TEST_DATABASE_URL` to a throwaway
  database; each test uses its own schema).
- The account/admin HTTP tests in `internal/httpapi` (`account_security_test.go`) still build
  their store with `store.New` (SQLite); they are not parametrized over pg.
- `DeleteUserData` relies on every user-owned table (including migrations 012-017 and 020:
  `model_pools`, `pv_*`, `account_*`, `user_deks`, `connector_use_log`, `task_plans`,
  `node_claims`, `keyd_leases`) having `user_id REFERENCES users(id) ON DELETE CASCADE`.
  A new migration that adds a user-owned table without that FK would leak rows on account
  deletion; the shared suites (`storetest.RunPVault/RunPools/RunKeyd`) assert the purge.
