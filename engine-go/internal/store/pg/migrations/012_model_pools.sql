-- +goose Up
-- Model pools: named groups of (key, model) members the hub load-balances over.
CREATE TABLE model_pools (
  id            text        PRIMARY KEY,
  user_id       text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  alias         text        NOT NULL,
  strategy      text        NOT NULL DEFAULT 'priority',
  allowed_fails integer     NOT NULL DEFAULT 3,
  cooldown_s    integer     NOT NULL DEFAULT 60,
  retry_budget  integer     NOT NULL DEFAULT 2,
  created_at    timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT model_pools_user_alias_key UNIQUE (user_id, alias)
);

CREATE TABLE model_pool_members (
  pool_id   text    NOT NULL REFERENCES model_pools(id) ON DELETE CASCADE,
  secret_id text    NOT NULL REFERENCES secrets(id) ON DELETE CASCADE,
  model     text    NOT NULL,
  weight    integer NOT NULL DEFAULT 1,
  priority  integer NOT NULL DEFAULT 0,
  enabled   boolean NOT NULL DEFAULT true,
  rpm_limit integer,
  tpm_limit integer,
  ord       integer NOT NULL,
  PRIMARY KEY (pool_id, ord)
);
CREATE INDEX model_pool_members_secret_idx ON model_pool_members (secret_id);

-- +goose Down
DROP TABLE model_pool_members;
DROP TABLE model_pools;
