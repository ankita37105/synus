-- +goose Up
-- Scale round (docs/autonomy-contract.md 6.2): per-project parallelism (tasks in
-- different threads of one project run together up to max_parallel, 1..32) and
-- the hub LLM proxy's per-user daily request counter, persisted so restarts and
-- replicas agree.
ALTER TABLE projects ADD COLUMN max_parallel integer NOT NULL DEFAULT 4
  CHECK (max_parallel BETWEEN 1 AND 32);

CREATE TABLE llm_usage_daily (
  user_id text   NOT NULL,
  day     text   NOT NULL,
  count   bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, day)
);

-- +goose Down
DROP TABLE llm_usage_daily;
ALTER TABLE projects DROP COLUMN max_parallel;
