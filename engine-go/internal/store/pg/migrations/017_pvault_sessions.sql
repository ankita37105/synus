-- Saved-session health, single-session site policy and background refresh bookkeeping
-- (docs/specs/PVAULT-NODE.md 3.6). Sites are keyed by the NODE origin hash (base64url SHA-256 of
-- "pv1|site|" || normalised origin); the hub never sees an origin, cookie or label from these tables.
-- Timestamps are unix seconds (bigint): the shared pvsql layer writes plain integers here.
-- +goose Up
CREATE TABLE pv_session_health (
  user_id     text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id     text   NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  blind_site  text   NOT NULL,
  status      text   NOT NULL CHECK (status IN ('fresh','expiring','expired')),
  captured_at bigint NOT NULL DEFAULT 0,
  updated_at  bigint NOT NULL,
  PRIMARY KEY (user_id, node_id, blind_site)
);
CREATE TABLE pv_site_policy (
  user_id        text    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  blind_site     text    NOT NULL,
  single_session integer NOT NULL DEFAULT 1,
  owner_node     text    NOT NULL DEFAULT '',
  updated_at     bigint  NOT NULL,
  PRIMARY KEY (user_id, blind_site)
);
CREATE TABLE pv_refresh (
  user_id    text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  blind_site text   NOT NULL,
  node_id    text   NOT NULL DEFAULT '',
  task_id    text   NOT NULL DEFAULT '',
  state      text   NOT NULL CHECK (state IN ('running','ok','failed')),
  error      text   NOT NULL DEFAULT '',
  started_at bigint NOT NULL,
  updated_at bigint NOT NULL,
  PRIMARY KEY (user_id, blind_site)
);
-- down: DROP TABLE pv_refresh; DROP TABLE pv_site_policy; DROP TABLE pv_session_health;

-- +goose Down
DROP TABLE IF EXISTS pv_refresh;
DROP TABLE IF EXISTS pv_site_policy;
DROP TABLE IF EXISTS pv_session_health;
