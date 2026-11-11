-- +goose Up
-- User files (uploads and agent-generated documents); bodies live in bytea.
CREATE TABLE files (
  id         text        PRIMARY KEY,
  user_id    text        NOT NULL,
  name       text        NOT NULL,
  mime       text        NOT NULL,
  size       bigint      NOT NULL,
  task_id    text        NOT NULL DEFAULT '',
  thread_id  text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  data       bytea       NOT NULL
);
CREATE INDEX files_user_idx ON files (user_id, created_at DESC);
CREATE INDEX files_thread_idx ON files (user_id, thread_id);

-- +goose Down
DROP TABLE files;
