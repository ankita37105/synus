-- +goose Up
-- Emoji reactions the user puts on messages. The composite FK drops them with
-- the message (thread delete); SQLite creates the table lazily in
-- store/reactions.go.
CREATE TABLE message_reactions (
  user_id    text        NOT NULL,
  message_id text        NOT NULL,
  thread_id  text        NOT NULL,
  emoji      text        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, message_id, emoji),
  FOREIGN KEY (user_id, message_id) REFERENCES messages (user_id, id) ON DELETE CASCADE
);
CREATE INDEX message_reactions_thread_idx ON message_reactions (user_id, thread_id);

-- +goose Down
DROP TABLE message_reactions;
