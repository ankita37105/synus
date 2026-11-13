-- +goose Up
-- Private Vault (docs/specs/PVAULT-API.md section 10): ciphertext, public keys and
-- bookkeeping only. The hub never holds a key that opens any of it.
CREATE TABLE pv_state (
  user_id     text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  lock_state  text    NOT NULL DEFAULT 'ok' CHECK (lock_state IN ('ok','reverify')),
  lock_reason text    NOT NULL DEFAULT '',
  locked_at   timestamptz,
  strict      boolean NOT NULL DEFAULT false,
  sign_pub    text    NOT NULL,
  inbox_pub   text    NOT NULL,
  roster      text    NOT NULL DEFAULT '',
  roster_sig  text    NOT NULL DEFAULT '',
  roster_ts   bigint  NOT NULL DEFAULT 0,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE pv_keywraps (
  user_id     text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id          text NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('passphrase','passkey','recovery','node')),
  label       text NOT NULL DEFAULT '',
  params      text NOT NULL DEFAULT '{}',
  wrapped_uvk text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, id)
);
CREATE TABLE pv_devices (
  user_id      text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id           text NOT NULL,
  name         text NOT NULL,
  pub_spki     text NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  revoked_at   timestamptz,
  PRIMARY KEY (user_id, id)
);
CREATE TABLE pv_items (
  user_id     text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id          text NOT NULL,
  type        text NOT NULL CHECK (type IN ('env','login','note','session','connector_dek')),
  version     bigint NOT NULL,
  ct          bytea  NOT NULL DEFAULT ''::bytea,
  wrapped_ik  text   NOT NULL DEFAULT '',
  size        integer NOT NULL DEFAULT 0,
  blind_site  text   NOT NULL DEFAULT '',
  deleted_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, id)
);
CREATE INDEX pv_items_site_idx ON pv_items (user_id, blind_site) WHERE blind_site <> '';
CREATE TABLE pv_sites (
  user_id    text NOT NULL,
  blind_site text NOT NULL,
  item_id    text NOT NULL,
  PRIMARY KEY (user_id, blind_site, item_id),
  FOREIGN KEY (user_id, item_id) REFERENCES pv_items(user_id, id) ON DELETE CASCADE
);
CREATE TABLE pv_node_grants (
  user_id         text NOT NULL,
  item_id         text NOT NULL,
  node_id         text NOT NULL,
  sealed_ik       text NOT NULL,
  state           text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','applied','failed')),
  applied_version bigint NOT NULL DEFAULT 0,
  error           text NOT NULL DEFAULT '',
  updated_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, item_id, node_id),
  FOREIGN KEY (user_id, item_id) REFERENCES pv_items(user_id, id) ON DELETE CASCADE,
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);
CREATE TABLE pv_node_keys (
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id    text NOT NULL,
  vault_pub  text NOT NULL,
  fp         text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, node_id),
  FOREIGN KEY (node_id, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);
CREATE TABLE pv_inbox (
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id         text NOT NULL,
  node_id    text NOT NULL,
  sealed     text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, id)
);
CREATE TABLE pv_session_open (
  session_id text PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  scope      text NOT NULL CHECK (scope IN ('open','enroll')),
  open_until bigint NOT NULL,
  device_id  text NOT NULL DEFAULT ''
);
CREATE TABLE pv_handshakes (
  id          text PRIMARY KEY,
  user_id     text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_id  text NOT NULL,
  device_id   text NOT NULL,
  challenge   text NOT NULL,
  origin      text NOT NULL,
  created_at  bigint NOT NULL,
  expires_at  bigint NOT NULL,
  used_at     bigint,
  sig_hash    text   NOT NULL DEFAULT ''
);
CREATE INDEX pv_handshakes_exp_idx ON pv_handshakes (expires_at);
CREATE TABLE pv_recoveries (
  user_id      text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id           text NOT NULL,
  node_id      text NOT NULL,
  status       text NOT NULL CHECK (status IN ('pending','ready','failed','cancelled')),
  sealed_request text NOT NULL,
  sealed_uvk   text NOT NULL DEFAULT '',
  attempts_left integer NOT NULL DEFAULT 5,
  ready_at     bigint NOT NULL,
  cancel_hash  text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL DEFAULT now(),
  resolved_at  timestamptz,
  PRIMARY KEY (user_id, id)
);
-- +goose Down
DROP TABLE pv_recoveries; DROP TABLE pv_handshakes; DROP TABLE pv_session_open; DROP TABLE pv_inbox; DROP TABLE pv_node_keys;
DROP TABLE pv_node_grants; DROP TABLE pv_sites; DROP TABLE pv_items; DROP TABLE pv_devices;
DROP TABLE pv_keywraps; DROP TABLE pv_state;
