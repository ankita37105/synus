-- +goose Up
-- Helper tasks the user cleared from the sidebar agents tree (history stays in the chat).
CREATE TABLE task_dismissed (
  user_id      text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  task_id      text        NOT NULL,
  dismissed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, task_id)
);

-- +goose Down
DROP TABLE task_dismissed;
