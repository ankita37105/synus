-- +goose Up
-- Core identity + per-user vault tables. The SQLite per-user vault.db files are
-- collapsed into user_id-leading tables; every vault table is keyed
-- (user_id, id) so ids chosen by clients can never collide across tenants.

-- pgvector is optional and handled Go-side (see vector.go), not here.

CREATE TABLE users (
  id         text PRIMARY KEY,
  email      text        NOT NULL,
  name       text        NOT NULL DEFAULT '',
  pw_hash    text        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT users_email_key UNIQUE (email)
);

CREATE TABLE agent_profiles (
  user_id    text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  name       text        NOT NULL,
  shape      text        NOT NULL,            -- orb | square | blob | spark
  color      text        NOT NULL,            -- #rrggbb
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- Per-user monotonic sync cursor. AppendEvent bumps last_seq with
-- UPDATE ... RETURNING in the same transaction that inserts the event; the row
-- lock serialises appends per user so commit order == seq order.
CREATE TABLE user_counters (
  user_id  text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  last_seq bigint NOT NULL DEFAULT 0
);

CREATE TABLE threads (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id         text        NOT NULL,
  title      text        NOT NULL DEFAULT '',
  node_id    text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY,   -- insertion-order tiebreak
  PRIMARY KEY (user_id, id)
);
CREATE INDEX threads_user_updated_idx ON threads (user_id, updated_at DESC, ord DESC);

-- No FK to threads on purpose: like the SQLite vault, messages/events/chunks
-- may reference a thread id that does not exist (e.g. "" for node events).
CREATE TABLE messages (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id         text        NOT NULL,
  thread_id  text        NOT NULL,
  role       text        NOT NULL,             -- user | assistant | system
  content    text        NOT NULL,
  task_id    text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY,
  PRIMARY KEY (user_id, id)
);
CREATE INDEX messages_thread_idx ON messages (user_id, thread_id, created_at, ord);

-- Append-only event log. payload is kept as text (not jsonb) so replay returns
-- the exact bytes that were appended.
CREATE TABLE sync_events (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  seq_id     bigint      NOT NULL,
  thread_id  text        NOT NULL,
  kind       text        NOT NULL,
  payload    text        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, seq_id)
);
CREATE INDEX sync_events_thread_idx ON sync_events (user_id, thread_id);

-- +goose Down
DROP TABLE sync_events;
DROP TABLE messages;
DROP TABLE threads;
DROP TABLE user_counters;
DROP TABLE agent_profiles;
DROP TABLE users;
