-- +goose NO TRANSACTION
-- +goose Up
-- Bot-private memory (Phase 4). This whole file runs outside a transaction
-- because the new dedup index is built CONCURRENTLY (no write lock on the hot
-- memories table). Every statement is idempotent, so a half-applied run is
-- repaired by simply re-running. (An interrupted CREATE INDEX CONCURRENTLY
-- leaves an INVALID index that IF NOT EXISTS skips: drop it by hand, then
-- re-run.)

ALTER TABLE memories ADD COLUMN IF NOT EXISTS bot_id       text   NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN IF NOT EXISTS scope        text   NOT NULL DEFAULT 'shared';
ALTER TABLE memories ADD COLUMN IF NOT EXISTS last_used_at bigint NOT NULL DEFAULT 0;
ALTER TABLE memories ADD COLUMN IF NOT EXISTS last_decay_at bigint NOT NULL DEFAULT 0;

-- Dedup: one CURRENT memory per (user, scope-bot, text hash). scope-bot is the
-- bot id for private memories and '' for shared ones, so the same text may
-- exist once shared and once in each bot. Existing rows are all shared, so the
-- new index can never conflict with data the old one accepted.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS memories_current_scope_hash_idx
  ON memories (user_id, (CASE WHEN scope = 'bot' THEN bot_id ELSE '' END), text_hash)
  WHERE valid_to IS NULL;
DROP INDEX CONCURRENTLY IF EXISTS memories_current_hash_idx;

CREATE INDEX CONCURRENTLY IF NOT EXISTS memories_user_bot_idx ON memories (user_id, bot_id) WHERE bot_id <> '';

-- Per-bot LLM usage (Phase 2 may add the same column; idempotent). The primary
-- key is untouched.
ALTER TABLE llm_usage_daily ADD COLUMN IF NOT EXISTS bot_id text NOT NULL DEFAULT '';

-- +goose Down
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS memories_current_hash_idx ON memories (user_id, text_hash) WHERE valid_to IS NULL;
DROP INDEX CONCURRENTLY IF EXISTS memories_user_bot_idx;
DROP INDEX CONCURRENTLY IF EXISTS memories_current_scope_hash_idx;
ALTER TABLE memories DROP COLUMN IF EXISTS last_decay_at;
ALTER TABLE memories DROP COLUMN IF EXISTS last_used_at;
ALTER TABLE memories DROP COLUMN IF EXISTS scope;
ALTER TABLE memories DROP COLUMN IF EXISTS bot_id;
