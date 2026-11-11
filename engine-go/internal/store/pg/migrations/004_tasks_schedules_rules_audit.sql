-- +goose Up
-- thread_id / node_id are plain text (no FK), matching the SQLite schema: a task
-- outlives its thread and node.
CREATE TABLE tasks (
  id          text PRIMARY KEY,
  user_id     text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  thread_id   text        NOT NULL,
  node_id     text        NOT NULL,
  title       text        NOT NULL DEFAULT '',
  status      text        NOT NULL,
  mode        text        NOT NULL DEFAULT '',
  model       text        NOT NULL DEFAULT '',
  started_at  timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,                            -- NULL = not finished
  steps_done  integer     NOT NULL DEFAULT 0,
  error       text        NOT NULL DEFAULT '',
  ord         bigint GENERATED ALWAYS AS IDENTITY
);
CREATE INDEX tasks_user_started_idx ON tasks (user_id, started_at DESC, ord DESC);
CREATE INDEX tasks_user_status_idx  ON tasks (user_id, status, started_at DESC);

-- Mirror of the schedules nodes report.
CREATE TABLE schedules (
  node_id     text        NOT NULL,
  id          text        NOT NULL,
  user_id     text        NOT NULL,
  name        text        NOT NULL DEFAULT '',
  cron        text        NOT NULL DEFAULT '',
  enabled     boolean     NOT NULL DEFAULT true,
  next_run    timestamptz,                            -- NULL = unknown
  last_status text        NOT NULL DEFAULT '',
  PRIMARY KEY (node_id, id),
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);
CREATE INDEX schedules_user_idx ON schedules (user_id, node_id, name, id);

-- One ordered list per user: jsonb array of {id, action, mode}.
CREATE TABLE rules (
  user_id    text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  body       jsonb       NOT NULL DEFAULT '[]'::jsonb,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- Security-relevant events. user_id has no FK so the trail survives account deletion.
CREATE TABLE audit_log (
  id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  user_id    text,
  actor      text        NOT NULL DEFAULT '',
  action     text        NOT NULL,
  target     text        NOT NULL DEFAULT '',
  meta       jsonb       NOT NULL DEFAULT '{}'::jsonb,
  ip         text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_user_idx ON audit_log (user_id, created_at DESC);
CREATE INDEX audit_log_created_idx ON audit_log (created_at);

-- +goose Down
DROP TABLE audit_log;
DROP TABLE rules;
DROP TABLE schedules;
DROP TABLE tasks;
