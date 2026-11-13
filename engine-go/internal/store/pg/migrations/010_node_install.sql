-- +goose Up
-- v3.3 VPS runtime: install progress/failure, versions and health per node.
ALTER TABLE nodes
  ADD COLUMN install_phase    text        NOT NULL DEFAULT '',
  ADD COLUMN install_error    text        NOT NULL DEFAULT '',
  ADD COLUMN install_log_tail text        NOT NULL DEFAULT '',
  ADD COLUMN install_at       timestamptz,                    -- NULL = no install activity yet
  ADD COLUMN install_opts     text        NOT NULL DEFAULT '{}',
  ADD COLUMN link_version     text        NOT NULL DEFAULT '',
  ADD COLUMN update_failed    text        NOT NULL DEFAULT '{}',
  ADD COLUMN agent_ok         boolean,                        -- NULL = not reported
  ADD COLUMN os               text        NOT NULL DEFAULT '',
  ADD COLUMN arch             text        NOT NULL DEFAULT '',
  ADD COLUMN caps             text        NOT NULL DEFAULT '[]';
CREATE INDEX nodes_status_idx ON nodes (status);

-- +goose Down
DROP INDEX nodes_status_idx;
ALTER TABLE nodes
  DROP COLUMN install_phase,
  DROP COLUMN install_error,
  DROP COLUMN install_log_tail,
  DROP COLUMN install_at,
  DROP COLUMN install_opts,
  DROP COLUMN link_version,
  DROP COLUMN update_failed,
  DROP COLUMN agent_ok,
  DROP COLUMN os,
  DROP COLUMN arch,
  DROP COLUMN caps;
