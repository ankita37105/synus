-- +goose NO TRANSACTION
-- +goose Up
-- Trigram index so message search (ILIKE '%term%' in search.go) does not seq-scan
-- the messages table. NO TRANSACTION because CREATE INDEX CONCURRENTLY cannot run
-- inside one: the build takes only a SHARE UPDATE EXCLUSIVE lock, so inserts and
-- updates on messages keep flowing (it just takes longer and scans the table twice).
-- pg_trgm is a trusted contrib extension (PG13+), so the database owner may create it.
-- Both statements are idempotent. If a CONCURRENTLY build is ever interrupted it
-- leaves an INVALID index that IF NOT EXISTS would skip: DROP INDEX it and re-run.
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE INDEX CONCURRENTLY IF NOT EXISTS messages_content_trgm_idx ON messages USING gin (content gin_trgm_ops);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS messages_content_trgm_idx;
