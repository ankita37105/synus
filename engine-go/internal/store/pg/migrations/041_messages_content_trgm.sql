-- +goose NO TRANSACTION
-- +goose Up
-- Trigram index so message search (ILIKE '%term%' in search.go) does not seq-scan
-- the messages table. This is an optimisation only, so the migration must never
-- stop the hub from starting:
--   * CREATE EXTENSION needs CREATE privilege on the database (pg_trgm is trusted
--     on PG13+, but a locked-down role may still lack it): failures are caught and
--     reported as a NOTICE, and search keeps working with a seq scan.
--   * CREATE INDEX CONCURRENTLY cannot run inside a DO block, and a plain
--     CONCURRENTLY statement would abort the migration when pg_trgm is missing. So
--     the index is built inside a DO block (guarded by the extension existing),
--     which takes a SHARE lock and blocks writes while it builds. That is only
--     acceptable for a small table, so: below 256 MB it is built here (with a 5s
--     lock_timeout so it never queues writers behind a long transaction); above
--     that it is skipped with a NOTICE carrying the exact CONCURRENTLY statement
--     for the operator to run at a quiet moment.
--   * An INVALID leftover (an interrupted earlier CONCURRENTLY build) is dropped
--     first, because IF NOT EXISTS would silently skip it.
-- Every step is idempotent. Each DO block runs as its own implicit transaction
-- (NO TRANSACTION), so one failing step does not undo the others.

-- +goose StatementBegin
DO $$
BEGIN
    CREATE EXTENSION IF NOT EXISTS pg_trgm;
EXCEPTION WHEN insufficient_privilege OR undefined_file OR feature_not_supported THEN
    RAISE NOTICE 'pg_trgm not installed (%): message search will use a sequential scan', SQLERRM;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
               WHERE c.relname = 'messages_content_trgm_idx' AND NOT i.indisvalid
                 AND c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = current_schema())) THEN
        DROP INDEX messages_content_trgm_idx;
        RAISE NOTICE 'dropped an invalid messages_content_trgm_idx left by an interrupted build';
    END IF;
EXCEPTION WHEN insufficient_privilege OR lock_not_available OR object_in_use THEN
    RAISE NOTICE 'could not drop invalid messages_content_trgm_idx (%): drop it manually', SQLERRM;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm') THEN
        RAISE NOTICE 'skipping messages_content_trgm_idx: pg_trgm is not installed';
    ELSIF to_regclass('messages_content_trgm_idx') IS NOT NULL THEN
        NULL; -- already built
    ELSIF pg_total_relation_size('messages') > 256 * 1024 * 1024 THEN
        RAISE NOTICE 'messages is large: build the index at a quiet moment with: CREATE INDEX CONCURRENTLY IF NOT EXISTS messages_content_trgm_idx ON messages USING gin (content gin_trgm_ops)';
    ELSE
        PERFORM set_config('lock_timeout', '5s', true);
        CREATE INDEX IF NOT EXISTS messages_content_trgm_idx ON messages USING gin (content gin_trgm_ops);
    END IF;
EXCEPTION WHEN insufficient_privilege OR undefined_object OR undefined_function OR feature_not_supported OR lock_not_available THEN
    RAISE NOTICE 'could not create messages_content_trgm_idx (%): message search will use a sequential scan', SQLERRM;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS messages_content_trgm_idx;
