-- +goose Up
-- Auto trust (orch/autoroster.go): per-user marks of exact (key, model id)
-- pairs seen faking tool use (gateway-hosted tools, agent_finished
-- error_code provider_side_tools). Model ids are stored exactly.
CREATE TABLE model_tool_marks (
  user_id   text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  secret_id text   NOT NULL DEFAULT '',
  model     text   NOT NULL,
  reason    text   NOT NULL DEFAULT '',
  count     bigint NOT NULL DEFAULT 0,
  last_seen bigint NOT NULL,
  PRIMARY KEY (user_id, secret_id, model)
);

-- +goose Down
DROP TABLE model_tool_marks;
