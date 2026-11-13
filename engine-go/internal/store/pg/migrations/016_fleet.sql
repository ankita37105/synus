-- +goose Up
-- Fleet (multi-server) orchestration: server tags/role, fan-out plans, task lane
-- columns and expiring exclusive resource claims.
ALTER TABLE nodes ADD COLUMN tags text NOT NULL DEFAULT '[]';
ALTER TABLE nodes ADD COLUMN role text NOT NULL DEFAULT '';

CREATE TABLE task_plans (
  id             text        PRIMARY KEY,
  user_id        text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  thread_id      text        NOT NULL DEFAULT '',
  parent_task_id text        NOT NULL DEFAULT '',
  status         text        NOT NULL DEFAULT 'running',
  max_parallel   integer     NOT NULL DEFAULT 4,
  lanes          text        NOT NULL DEFAULT '[]',
  created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX task_plans_thread_idx ON task_plans (user_id, thread_id, created_at DESC);

ALTER TABLE tasks ADD COLUMN plan_id    text    NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN lane_label text    NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN attempt    integer NOT NULL DEFAULT 0;
CREATE INDEX tasks_plan_idx ON tasks (user_id, plan_id) WHERE plan_id <> '';

-- A claim is a lock that always expires: holders extend it while their task
-- runs, a crashed hub or lane leaves nothing behind for longer than the TTL.
CREATE TABLE node_claims (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  resource   text        NOT NULL,
  holder     text        NOT NULL,
  label      text        NOT NULL DEFAULT '',
  node_id    text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  PRIMARY KEY (user_id, resource)
);
CREATE INDEX node_claims_holder_idx ON node_claims (user_id, holder);
CREATE INDEX node_claims_expiry_idx ON node_claims (expires_at);

-- +goose Down
DROP TABLE node_claims;
DROP INDEX tasks_plan_idx;
ALTER TABLE tasks DROP COLUMN attempt;
ALTER TABLE tasks DROP COLUMN lane_label;
ALTER TABLE tasks DROP COLUMN plan_id;
DROP TABLE task_plans;
ALTER TABLE nodes DROP COLUMN role;
ALTER TABLE nodes DROP COLUMN tags;
