-- +goose Up
-- Phase 6: task board items (a board is a project or a bot) and the daily
-- brief settings, which live on the per-user settings row.

CREATE TABLE board_items (
  id              text PRIMARY KEY,
  user_id         text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  board_id        text        NOT NULL,
  title           text        NOT NULL,
  status          text        NOT NULL DEFAULT 'todo' CHECK (status IN ('todo','in_progress','blocked','done')),
  assignee_bot_id text        NOT NULL DEFAULT '',
  blocked_reason  text        NOT NULL DEFAULT '',
  ref             text        NOT NULL DEFAULT '',
  sort            integer     NOT NULL DEFAULT 0,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  ord             bigint GENERATED ALWAYS AS IDENTITY
);
CREATE INDEX board_items_board_idx    ON board_items (user_id, board_id, status, sort);
CREATE INDEX board_items_status_idx   ON board_items (user_id, status);
CREATE INDEX board_items_assignee_idx ON board_items (user_id, assignee_bot_id);

ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS brief_enabled boolean     NOT NULL DEFAULT true;
ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS brief_time    text        NOT NULL DEFAULT '08:00';
ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS brief_tz      text        NOT NULL DEFAULT '';
ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS brief_last_at timestamptz;

-- +goose Down
ALTER TABLE user_settings DROP COLUMN IF EXISTS brief_last_at;
ALTER TABLE user_settings DROP COLUMN IF EXISTS brief_tz;
ALTER TABLE user_settings DROP COLUMN IF EXISTS brief_time;
ALTER TABLE user_settings DROP COLUMN IF EXISTS brief_enabled;
DROP TABLE board_items;
