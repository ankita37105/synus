-- +goose Up
-- synus-keyd (docs/specs/KEYD.md section 5): per-user data keys wrapped by keyd,
-- and the connector credential-use log.
CREATE TABLE user_deks (
  user_id     text    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  ver         integer NOT NULL,
  dek_wrapped bytea   NOT NULL,
  active      boolean NOT NULL DEFAULT true,
  created_at  timestamptz NOT NULL DEFAULT now(),
  retired_at  timestamptz,
  PRIMARY KEY (user_id, ver)
);
CREATE UNIQUE INDEX user_deks_active_idx ON user_deks (user_id) WHERE active;

CREATE TABLE connector_use_log (
  id           bigserial PRIMARY KEY,
  user_id      text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  connector_id text   NOT NULL,
  node_id      text   NOT NULL DEFAULT '',        -- '' = hub / cloud chat
  tool         text   NOT NULL DEFAULT '',
  purpose      text   NOT NULL,                   -- mcp_call | oauth_refresh | connector_test | lease_put | lease_get | lease_drop | hubkey_unwrap | dek_rotate | connector_revoke | zk_enable | zk_disable
  task_id      text   NOT NULL DEFAULT '',
  ok           boolean NOT NULL,
  code         text   NOT NULL DEFAULT '',        -- error code when not ok
  at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX connector_use_log_user_idx ON connector_use_log (user_id, at DESC);
CREATE INDEX connector_use_log_conn_idx ON connector_use_log (user_id, connector_id, at DESC);

-- +goose Down
DROP TABLE connector_use_log;
DROP TABLE user_deks;
