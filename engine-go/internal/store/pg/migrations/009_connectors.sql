-- +goose Up
-- Connectors (v3.2): connected accounts. Tokens/secrets live only in `blob`,
-- envelope-encrypted by the hub (AES-256-GCM, AAD user_id|connector_id).
CREATE TABLE connectors (
  id         text        NOT NULL,
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  type       text        NOT NULL,
  label      text        NOT NULL,
  status     text        NOT NULL DEFAULT 'connected',
  account    text        NOT NULL DEFAULT '',
  scopes     text        NOT NULL DEFAULT '[]',
  mcp_url    text        NOT NULL DEFAULT '',
  mcp_auth   text        NOT NULL DEFAULT '',
  mcp_header text        NOT NULL DEFAULT '',
  catalog_id text        NOT NULL DEFAULT '',
  blob       bytea       NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, id)
);
CREATE INDEX connectors_user_idx ON connectors (user_id, created_at);

-- In-flight OAuth authorizations (key = sha256 of the state value).
CREATE TABLE connector_pending (
  key        text        PRIMARY KEY,
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  blob       bytea       NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE INDEX connector_pending_exp_idx ON connector_pending (expires_at);

-- Dynamically registered OAuth clients (RFC 7591) per user and authorization server.
CREATE TABLE connector_clients (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  server     text        NOT NULL,
  blob       bytea       NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, server)
);

-- Who called which connector tool (never message bodies).
CREATE TABLE connector_audit (
  id           bigserial   PRIMARY KEY,
  user_id      text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  connector_id text        NOT NULL,
  tool         text        NOT NULL,
  task_id      text        NOT NULL DEFAULT '',
  at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX connector_audit_user_idx ON connector_audit (user_id, at DESC);

-- +goose Down
DROP TABLE connector_audit;
DROP TABLE connector_clients;
DROP TABLE connector_pending;
DROP TABLE connectors;
