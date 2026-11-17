-- Staged rollout of server updates (canary). One row holds the JSON rollout state
-- (soak time, admin-flagged canary servers, phase of the current release).
-- +goose Up
CREATE TABLE update_rollout (
  id         integer PRIMARY KEY CHECK (id = 1),
  state      text    NOT NULL DEFAULT '{}',
  updated_at bigint  NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE update_rollout;
