-- +goose Up
-- Composite UNIQUE(id, user_id) on parents lets children carry a composite FK
-- (x_id, user_id), so the database itself makes cross-tenant links impossible.

CREATE TABLE nodes (
  id               text PRIMARY KEY,
  user_id          text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name             text        NOT NULL,
  host             text        NOT NULL DEFAULT '',
  port             integer     NOT NULL DEFAULT 22,
  status           text        NOT NULL,
  host_fingerprint text        NOT NULL DEFAULT '',
  pubkey           text        NOT NULL DEFAULT '',
  agent_version    text        NOT NULL DEFAULT '',
  cpu_pct          double precision NOT NULL DEFAULT 0,
  mem_used_mb      bigint      NOT NULL DEFAULT 0,
  mem_total_mb     bigint      NOT NULL DEFAULT 0,
  disk_used_gb     double precision NOT NULL DEFAULT 0,
  disk_total_gb    double precision NOT NULL DEFAULT 0,
  last_seen        timestamptz,                       -- NULL = never connected
  created_at       timestamptz NOT NULL DEFAULT now(),
  ord              bigint GENERATED ALWAYS AS IDENTITY,
  CONSTRAINT nodes_id_user_key UNIQUE (id, user_id)
);
CREATE INDEX nodes_user_idx ON nodes (user_id, created_at, ord);

-- The node daemon credential: only sha256(token) is stored. One live token per
-- node; re-registering replaces it.
CREATE TABLE node_tokens (
  node_id    text PRIMARY KEY,
  user_id    text        NOT NULL,
  token_hash text        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT node_tokens_hash_key UNIQUE (token_hash),
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);

-- Single-use join tokens (sha256 hex of the token).
CREATE TABLE join_tokens (
  token_hash text PRIMARY KEY,
  node_id    text        NOT NULL,
  user_id    text        NOT NULL,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,                             -- NULL = unused
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);
CREATE INDEX join_tokens_node_idx ON join_tokens (node_id);

-- Secret METADATA only. Plaintext never reaches the hub.
CREATE TABLE secrets (
  id         text PRIMARY KEY,
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       text        NOT NULL,                    -- model | env
  label      text        NOT NULL,
  meta       jsonb       NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY,
  CONSTRAINT secrets_id_user_key UNIQUE (id, user_id)
);
CREATE INDEX secrets_user_idx ON secrets (user_id, created_at, ord);

-- Per (secret, node) delivery state. Holds NO ciphertext.
CREATE TABLE secret_nodes (
  secret_id  text        NOT NULL,
  node_id    text        NOT NULL,
  user_id    text        NOT NULL,
  state      text        NOT NULL CHECK (state IN ('pending', 'acked', 'error')),
  error      text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY,
  PRIMARY KEY (secret_id, node_id),
  FOREIGN KEY (secret_id, user_id) REFERENCES secrets(id, user_id) ON DELETE CASCADE,
  FOREIGN KEY (node_id, user_id)   REFERENCES nodes(id, user_id)   ON DELETE CASCADE
);
CREATE INDEX secret_nodes_node_idx ON secret_nodes (node_id, state);
CREATE INDEX secret_nodes_user_idx ON secret_nodes (user_id);

-- The per-node crypto_box_seal ciphertext. A row exists ONLY while the node has
-- not acked; AckSecret DELETEs it (physically, not blanked).
CREATE TABLE secret_sealed (
  secret_id  text        NOT NULL,
  node_id    text        NOT NULL,
  sealed     text        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (secret_id, node_id),
  FOREIGN KEY (secret_id, node_id) REFERENCES secret_nodes(secret_id, node_id) ON DELETE CASCADE
);

-- delete_secret commands a node has not acknowledged yet (replayed on reconnect).
-- The secret row is gone by then, so secret_id is deliberately not an FK.
CREATE TABLE secret_deletes (
  node_id    text        NOT NULL,
  user_id    text        NOT NULL,
  secret_id  text        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY,
  PRIMARY KEY (node_id, secret_id),
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE secret_deletes;
DROP TABLE secret_sealed;
DROP TABLE secret_nodes;
DROP TABLE secrets;
DROP TABLE join_tokens;
DROP TABLE node_tokens;
DROP TABLE nodes;
