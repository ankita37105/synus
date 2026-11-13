-- +goose Up
-- Per-user preferences (absent row = defaults).
CREATE TABLE user_settings (
  user_id             text        PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  auto_update_servers boolean     NOT NULL DEFAULT true,
  updated_at          timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE user_settings;
