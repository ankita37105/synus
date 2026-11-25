-- +goose Up
-- Phase 7: which bot answers on a chat app (Telegram, Discord, Slack) set up on
-- one server. No row = the user's default bot. Bots are archived, never
-- deleted, so there is no FK to bots; node_id has none either (a removed server
-- leaves a harmless row the HTTP layer ignores).

CREATE TABLE gateway_bots (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id    text        NOT NULL,
  platform   text        NOT NULL CHECK (platform IN ('telegram','discord','slack')),
  bot_id     text        NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, node_id, platform)
);

-- +goose Down
DROP TABLE gateway_bots;
