-- control.db — platform-wide state. One file for the whole deployment.
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;
PRAGMA foreign_keys=ON;

CREATE TABLE IF NOT EXISTS users(
  id         TEXT PRIMARY KEY,
  email      TEXT UNIQUE NOT NULL,
  name       TEXT NOT NULL DEFAULT '',
  pw_hash    TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

-- The user's named agent identity (name + simple avatar).
CREATE TABLE IF NOT EXISTS agent_profiles(
  user_id    TEXT PRIMARY KEY REFERENCES users(id),
  name       TEXT NOT NULL,
  shape      TEXT NOT NULL,            -- 'orb' | 'square' | 'blob' | 'spark'
  color      TEXT NOT NULL,            -- '#rrggbb'
  updated_at INTEGER NOT NULL
);

-- Nodes: user VPSes running synus-link. Only a hash of the node token is kept.
CREATE TABLE IF NOT EXISTS nodes(
  id               TEXT PRIMARY KEY,
  user_id          TEXT NOT NULL REFERENCES users(id),
  name             TEXT NOT NULL,
  host             TEXT NOT NULL DEFAULT '',
  port             INTEGER NOT NULL DEFAULT 22,
  status           TEXT NOT NULL,
  host_fingerprint TEXT NOT NULL DEFAULT '',
  pubkey           TEXT NOT NULL DEFAULT '',
  agent_version    TEXT NOT NULL DEFAULT '',
  token_hash       TEXT NOT NULL DEFAULT '',
  cpu_pct          REAL NOT NULL DEFAULT 0,
  mem_used_mb      INTEGER NOT NULL DEFAULT 0,
  mem_total_mb     INTEGER NOT NULL DEFAULT 0,
  disk_used_gb     REAL NOT NULL DEFAULT 0,
  disk_total_gb    REAL NOT NULL DEFAULT 0,
  last_seen        INTEGER NOT NULL DEFAULT 0,
  created_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_nodes_user ON nodes(user_id);
CREATE INDEX IF NOT EXISTS idx_nodes_token ON nodes(token_hash);

-- Single-use join tokens (sha256 hex of the token).
CREATE TABLE IF NOT EXISTS join_tokens(
  token_hash TEXT PRIMARY KEY,
  node_id    TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at    INTEGER NOT NULL DEFAULT 0
);

-- Secret METADATA. Plaintext never reaches the hub.
CREATE TABLE IF NOT EXISTS secrets(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id),
  kind       TEXT NOT NULL,
  label      TEXT NOT NULL,
  meta       TEXT NOT NULL DEFAULT '{}',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_secrets_user ON secrets(user_id);

-- Per (secret, node): the sealed ciphertext lives here ONLY while state='pending'.
CREATE TABLE IF NOT EXISTS secret_nodes(
  secret_id  TEXT NOT NULL REFERENCES secrets(id) ON DELETE CASCADE,
  node_id    TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  state      TEXT NOT NULL,           -- 'pending' | 'acked' | 'error'
  sealed     TEXT NOT NULL DEFAULT '',
  error      TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY(secret_id, node_id)
);
CREATE INDEX IF NOT EXISTS idx_secret_nodes_node ON secret_nodes(node_id, state);

-- Hub-stored model keys (storage "hub"): envelope-encrypted blob, never plaintext.
CREATE TABLE IF NOT EXISTS secret_blobs(
  secret_id  TEXT PRIMARY KEY REFERENCES secrets(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL,
  blob       BLOB NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS tasks(
  id          TEXT PRIMARY KEY,
  user_id     TEXT NOT NULL REFERENCES users(id),
  thread_id   TEXT NOT NULL,
  node_id     TEXT NOT NULL,
  title       TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL,
  mode        TEXT NOT NULL DEFAULT '',
  model       TEXT NOT NULL DEFAULT '',
  started_at  INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  steps_done  INTEGER NOT NULL DEFAULT 0,
  error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_tasks_user ON tasks(user_id, started_at);

CREATE TABLE IF NOT EXISTS schedules(
  node_id     TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  id          TEXT NOT NULL,
  user_id     TEXT NOT NULL,
  name        TEXT NOT NULL DEFAULT '',
  cron        TEXT NOT NULL DEFAULT '',
  enabled     INTEGER NOT NULL DEFAULT 1,
  next_run    INTEGER NOT NULL DEFAULT 0,
  last_status TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(node_id, id)
);
CREATE INDEX IF NOT EXISTS idx_schedules_user ON schedules(user_id);

CREATE TABLE IF NOT EXISTS rules(
  user_id    TEXT PRIMARY KEY REFERENCES users(id),
  body       TEXT NOT NULL,           -- JSON array of {id, action, mode}
  updated_at INTEGER NOT NULL
);

-- delete_secret frames a node has not acknowledged yet (sent on reconnect).
CREATE TABLE IF NOT EXISTS secret_deletes(
  node_id    TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  secret_id  TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY(node_id, secret_id)
);

-- v2.1: projects. A project lives on one node at a time (node_id empty = auto/unpinned).
-- The (user_id, slug) unique index and the v2.1 task columns (project_id, parent_task_id,
-- model_secret_id, prompt, summary) are added by migrateProjects so older databases upgrade in place.
CREATE TABLE IF NOT EXISTS projects(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id),
  name       TEXT NOT NULL,
  slug       TEXT NOT NULL,
  node_id    TEXT NOT NULL DEFAULT '',
  status     TEXT NOT NULL DEFAULT 'active',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

-- v3.2 connectors: tokens/secrets only inside the envelope-encrypted blob.
CREATE TABLE IF NOT EXISTS connectors(
  id         TEXT NOT NULL,
  user_id    TEXT NOT NULL REFERENCES users(id),
  type       TEXT NOT NULL,
  label      TEXT NOT NULL,
  status     TEXT NOT NULL DEFAULT 'connected',
  account    TEXT NOT NULL DEFAULT '',
  scopes     TEXT NOT NULL DEFAULT '[]',
  mcp_url    TEXT NOT NULL DEFAULT '',
  mcp_auth   TEXT NOT NULL DEFAULT '',
  mcp_header TEXT NOT NULL DEFAULT '',
  catalog_id TEXT NOT NULL DEFAULT '',
  blob       BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(user_id, id)
);
CREATE TABLE IF NOT EXISTS connector_pending(
  key        TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id),
  blob       BLOB NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS connector_clients(
  user_id    TEXT NOT NULL REFERENCES users(id),
  server     TEXT NOT NULL,
  blob       BLOB NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(user_id, server)
);
CREATE TABLE IF NOT EXISTS connector_audit(
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id      TEXT NOT NULL REFERENCES users(id),
  connector_id TEXT NOT NULL,
  tool         TEXT NOT NULL,
  task_id      TEXT NOT NULL DEFAULT '',
  at           INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_connector_audit_user ON connector_audit(user_id, at);

-- Per-user preferences (one row per user; absent row = defaults).
CREATE TABLE IF NOT EXISTS user_settings(
  user_id             TEXT PRIMARY KEY REFERENCES users(id),
  auto_update_servers INTEGER NOT NULL DEFAULT 1,
  updated_at          INTEGER NOT NULL
);
