# Reserved migration numbers (2026-11-13 plan)

- 012 model pools (`model_pools`, `model_pool_members`)
- 013 Private Vault (`pv_*`)
- 014 account security (`account_totp`, `account_backup_codes`, `account_otps`, `account_passkeys`, `account_email`)
- 015 keyd / connector audit (`user_deks`, `connector_use_log`)
- 016 fleet (`nodes.tags`, `nodes.role`, `task_plans`, task lane columns, `node_claims`)

SQLite: each feature creates its own tables lazily in its own store file
(pattern: `internal/store/admin.go`), never in `schema_control.sql`.
- 017 Private Vault saved sessions (pv_session_health, pv_site_policy, pv_refresh)
- 018 update canary (`update_rollout`)
- 019 unused (skipped; do not reuse)
- 020 keyd lease registry (`keyd_leases`)
- 021 missions (`thread_missions`, `thread_settings`, `thread_seen`)
- 022 project max_parallel (`projects.max_parallel`) and hub LLM proxy daily usage (`llm_usage_daily`)
- 023 Auto unreliable tool models (`model_tool_marks`)
- 024 shared memory (`memories`, `mem_entities`, `mem_edges`, `mem_mentions`, `notes`; optional pgvector `halfvec(384)` embedding, else `bytea`)
- 025 Private Vault peer delivery (`pv_peer`)
- 026 message read receipts (`messages.read_at`)
- 027 bots (`bots`, `bot_folders`; threads.bot_id/kind/summary/session_epoch/last_preview; tasks.bot_id/origin/hop; messages.author_kind/author_bot_id)
- 028 routines (`routines`, `routine_runs`, `triggers`, `trigger_events`; `llm_usage_daily` + bot_id/tokens_in/tokens_out with PK (user_id, day, bot_id); `messages.meta`)
- 029 bot messaging (`channel_members`, `bot_links`; `messages.meta`)
- 030 bot rules (`bot_rules`, `bot_connectors`, `review_log`)
- 031 bot-private memory (`memories.bot_id/scope/last_used_at/last_decay_at`, scoped dedup index built CONCURRENTLY, `llm_usage_daily.bot_id`); `-- +goose NO TRANSACTION`, idempotent statements only
- 032 bot templates (`templates`, `template_installs`)
- 033 task board + daily brief (board_items; user_settings.brief_enabled/brief_time/brief_tz/brief_last_at; SQLite adds the brief columns with ensureColumn)
- 034 routine quiet option (`routines.always_report`)
- 035 unused (reserved for setup packs, which need no table — goose allows the gap)
- 036 gateway bots (gateway_bots: which bot answers on Telegram/Discord/Slack per server); SQLite creates it lazily in store/gatewaybots.go
- 037 inbox dismissals (`inbox_dismissed`; SQLite creates it lazily next to board_items)
