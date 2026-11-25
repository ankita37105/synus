-- +goose Up
-- Inbox: per-user dismissed items (failed runs and routine results).
CREATE TABLE inbox_dismissed (
  user_id      text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id      text        NOT NULL,
  dismissed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, item_id)
);

-- +goose Down
DROP TABLE inbox_dismissed;
