-- +goose Up
-- v2.1 projects & multi-server (docs/SYNUS-API.md). Additive only: existing rows
-- keep working (empty project_id = quick chat / unpinned).

CREATE TABLE projects (
  id         text PRIMARY KEY,
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       text        NOT NULL,
  slug       text        NOT NULL,
  node_id    text        NOT NULL DEFAULT '',          -- '' = Auto (unpinned)
  status     text        NOT NULL DEFAULT 'active',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY,
  CONSTRAINT projects_user_slug_key UNIQUE (user_id, slug)
);
CREATE INDEX projects_user_idx ON projects (user_id, created_at DESC, ord DESC);

ALTER TABLE threads ADD COLUMN project_id text NOT NULL DEFAULT '';
CREATE INDEX threads_project_idx ON threads (user_id, project_id) WHERE project_id <> '';

ALTER TABLE tasks ADD COLUMN project_id      text NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN parent_task_id  text NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN model_secret_id text NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN prompt          text NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN summary         text NOT NULL DEFAULT '';
CREATE INDEX tasks_project_idx ON tasks (user_id, project_id, status) WHERE project_id <> '';
CREATE INDEX tasks_parent_idx  ON tasks (user_id, parent_task_id) WHERE parent_task_id <> '';

-- +goose Down
DROP INDEX tasks_parent_idx;
DROP INDEX tasks_project_idx;
ALTER TABLE tasks DROP COLUMN summary;
ALTER TABLE tasks DROP COLUMN prompt;
ALTER TABLE tasks DROP COLUMN model_secret_id;
ALTER TABLE tasks DROP COLUMN parent_task_id;
ALTER TABLE tasks DROP COLUMN project_id;
DROP INDEX threads_project_idx;
ALTER TABLE threads DROP COLUMN project_id;
DROP TABLE projects;
