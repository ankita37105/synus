# Reserved migration numbers (2026-11-13 plan)

- 012 model pools (`model_pools`, `model_pool_members`)
- 013 Private Vault (`pv_*`)
- 014 account security (`account_totp`, `account_backup_codes`, `account_otps`, `account_passkeys`, `account_email`)
- 015 keyd / connector audit (`user_deks`, `connector_use_log`)
- 016 fleet (`nodes.tags`, `nodes.role`, `task_plans`, task lane columns, `node_claims`)

SQLite: each feature creates its own tables lazily in its own store file
(pattern: `internal/store/admin.go`), never in `schema_control.sql`.
- 017 Private Vault saved sessions (pv_session_health, pv_site_policy, pv_refresh)
