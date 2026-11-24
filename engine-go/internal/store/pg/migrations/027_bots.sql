-- +goose Up
-- Bots as the core object (Phase 1). A user has many named, long-lived bots;
-- the old single agent profile becomes the user's default bot. Threads, tasks
-- and messages gain bot attribution. The backfill below is idempotent: it only
-- touches users without a default bot and rows whose new columns are still ''.

CREATE TABLE bot_folders (
  id        text PRIMARY KEY,
  user_id   text    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name      text    NOT NULL DEFAULT '',
  sort      integer NOT NULL DEFAULT 0,
  collapsed boolean NOT NULL DEFAULT false,
  ord       bigint GENERATED ALWAYS AS IDENTITY
);
CREATE INDEX bot_folders_user_idx ON bot_folders (user_id, sort, ord);

CREATE TABLE bots (
  id                  text PRIMARY KEY,
  user_id             text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  handle              text        NOT NULL,
  name                text        NOT NULL DEFAULT '',
  label               text        NOT NULL DEFAULT '',
  instructions        text        NOT NULL DEFAULT '',
  avatar_shape        text        NOT NULL DEFAULT 'orb',
  avatar_color        integer     NOT NULL DEFAULT 1,
  avatar_legacy_color text        NOT NULL DEFAULT '',
  folder_id           text        NOT NULL DEFAULT '',
  pinned              boolean     NOT NULL DEFAULT false,
  hidden              boolean     NOT NULL DEFAULT false,
  sort                integer     NOT NULL DEFAULT 0,
  model               text        NOT NULL DEFAULT '',
  model_secret_id     text        NOT NULL DEFAULT '',
  pool_id             text        NOT NULL DEFAULT '',
  node_id             text        NOT NULL DEFAULT '',
  notify              boolean     NOT NULL DEFAULT false,
  is_default          boolean     NOT NULL DEFAULT false,
  dm_thread_id        text        NOT NULL DEFAULT '',
  memory_policy       text        NOT NULL DEFAULT 'shared+private',
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  archived_at         timestamptz,
  ord                 bigint GENERATED ALWAYS AS IDENTITY,
  CONSTRAINT bots_user_handle_key UNIQUE (user_id, handle)
);
CREATE UNIQUE INDEX bots_user_default_idx ON bots (user_id) WHERE is_default;
CREATE INDEX bots_user_sort_idx ON bots (user_id, sort, created_at, ord);

ALTER TABLE threads ADD COLUMN IF NOT EXISTS bot_id        text    NOT NULL DEFAULT '';
ALTER TABLE threads ADD COLUMN IF NOT EXISTS kind          text    NOT NULL DEFAULT '';
ALTER TABLE threads ADD COLUMN IF NOT EXISTS summary       text    NOT NULL DEFAULT '';
ALTER TABLE threads ADD COLUMN IF NOT EXISTS session_epoch integer NOT NULL DEFAULT 0;
ALTER TABLE threads ADD COLUMN IF NOT EXISTS last_preview  text    NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS threads_user_bot_idx ON threads (user_id, bot_id);

ALTER TABLE tasks ADD COLUMN IF NOT EXISTS bot_id text    NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS origin text    NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS hop    integer NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS tasks_user_bot_idx ON tasks (user_id, bot_id);

ALTER TABLE messages ADD COLUMN IF NOT EXISTS author_kind   text NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN IF NOT EXISTS author_bot_id text NOT NULL DEFAULT '';

-- backfill:begin (re-run by the pg integration test; keep every statement idempotent)
-- One default bot per user from agent_profiles, or "Synus" (orb, ember) without
-- a profile. The id is md5(user || marker): the same 32-hex shape as newID().
-- The handle is the slug of the name (store.slugHandle does the same in Go);
-- a clash with an existing handle gets a short suffix.
INSERT INTO bots (id, user_id, handle, name, avatar_shape, avatar_color, avatar_legacy_color,
                  is_default, memory_policy, created_at, updated_at)
SELECT md5(src.user_id || ':synus-default-bot'),
       src.user_id,
       CASE WHEN EXISTS (SELECT 1 FROM bots x WHERE x.user_id = src.user_id AND x.handle = src.handle)
            THEN src.handle || '-' || substr(md5(src.user_id || ':synus-default-bot'), 1, 4)
            ELSE src.handle END,
       src.name, src.shape, src.color, src.legacy, true, 'shared+private', now(), now()
FROM (
  SELECT u.id AS user_id,
         COALESCE(NULLIF(left(trim(p.name), 40), ''), 'Synus') AS name,
         COALESCE(NULLIF(trim(both '-' from regexp_replace(
             lower(COALESCE(NULLIF(left(trim(p.name), 40), ''), 'Synus')), '[^a-z0-9]+', '-', 'g')), ''),
           'synus') AS handle,
         COALESCE(NULLIF(p.shape, ''), 'orb') AS shape,
         CASE WHEN p.user_id IS NULL THEN 1
              ELSE CASE lower(p.color)
                     WHEN '#2f7bff' THEN 6
                     WHEN '#8b5cf6' THEN 7
                     WHEN '#ec4899' THEN 8
                     WHEN '#f97316' THEN 1
                     WHEN '#eab308' THEN 3
                     WHEN '#22c55e' THEN 4
                     WHEN '#14b8a6' THEN 5
                     WHEN '#a1a1a1' THEN 10
                     ELSE 6 END
         END AS color,
         COALESCE(p.color, '') AS legacy
  FROM users u LEFT JOIN agent_profiles p ON p.user_id = u.id
  WHERE NOT EXISTS (SELECT 1 FROM bots b WHERE b.user_id = u.id AND b.is_default)
) src
ON CONFLICT DO NOTHING;

-- Every existing chat becomes a topic thread of the user's default bot.
UPDATE threads t SET bot_id = b.id
FROM bots b
WHERE b.user_id = t.user_id AND b.is_default AND t.bot_id = '';
UPDATE threads SET kind = 'topic' WHERE kind = '';

UPDATE tasks t SET bot_id = b.id
FROM bots b
WHERE b.user_id = t.user_id AND b.is_default AND t.bot_id = '';

UPDATE messages SET author_kind = CASE role WHEN 'user' THEN 'user' WHEN 'assistant' THEN 'bot' ELSE 'system' END
WHERE author_kind = '';
-- backfill:end

-- +goose Down
ALTER TABLE messages DROP COLUMN IF EXISTS author_bot_id;
ALTER TABLE messages DROP COLUMN IF EXISTS author_kind;
DROP INDEX IF EXISTS tasks_user_bot_idx;
ALTER TABLE tasks DROP COLUMN IF EXISTS hop;
ALTER TABLE tasks DROP COLUMN IF EXISTS origin;
ALTER TABLE tasks DROP COLUMN IF EXISTS bot_id;
DROP INDEX IF EXISTS threads_user_bot_idx;
ALTER TABLE threads DROP COLUMN IF EXISTS last_preview;
ALTER TABLE threads DROP COLUMN IF EXISTS session_epoch;
ALTER TABLE threads DROP COLUMN IF EXISTS summary;
ALTER TABLE threads DROP COLUMN IF EXISTS kind;
ALTER TABLE threads DROP COLUMN IF EXISTS bot_id;
DROP TABLE bots;
DROP TABLE bot_folders;
