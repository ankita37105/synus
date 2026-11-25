-- +goose Up
-- Bot-to-bot messaging and channels (Phase 3, docs/specs/PHASE3-BOT-MESSAGING.md).
-- A channel is a thread with kind 'channel'; channel_members is its roster
-- (at most 6 bots, exactly one lead). bot_links records every bot-to-bot
-- message and reply for the loop guard, idempotency (request_key) and the
-- expandable "exchange" in the chat. messages.meta carries timeline-line JSON.

CREATE TABLE channel_members (
  thread_id text        NOT NULL,
  user_id   text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id    text        NOT NULL,
  is_lead   boolean     NOT NULL DEFAULT false,
  sort      integer     NOT NULL DEFAULT 0,
  joined_at timestamptz NOT NULL DEFAULT now(),
  ord       bigint GENERATED ALWAYS AS IDENTITY,
  PRIMARY KEY (thread_id, bot_id),
  FOREIGN KEY (user_id, thread_id) REFERENCES threads(user_id, id) ON DELETE CASCADE
);
CREATE INDEX channel_members_user_bot_idx ON channel_members (user_id, bot_id);
CREATE UNIQUE INDEX channel_members_lead_idx ON channel_members (thread_id) WHERE is_lead;

CREATE TABLE bot_links (
  id             text PRIMARY KEY,
  user_id        text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  request_key    text        NOT NULL DEFAULT '',
  from_bot_id    text        NOT NULL,
  to_bot_id      text        NOT NULL,
  from_task_id   text        NOT NULL DEFAULT '',
  to_task_id     text        NOT NULL DEFAULT '',
  from_thread_id text        NOT NULL DEFAULT '',
  to_thread_id   text        NOT NULL DEFAULT '',
  kind           text        NOT NULL DEFAULT 'message',
  parent_link_id text        NOT NULL DEFAULT '',
  hop            integer     NOT NULL DEFAULT 0,
  expect_reply   boolean     NOT NULL DEFAULT true,
  status         text        NOT NULL DEFAULT 'sent',
  reason         text        NOT NULL DEFAULT '',
  text           text        NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL DEFAULT now(),
  ord            bigint GENERATED ALWAYS AS IDENTITY
);
CREATE UNIQUE INDEX bot_links_request_key_idx ON bot_links (user_id, request_key) WHERE request_key <> '';
CREATE INDEX bot_links_user_time_idx ON bot_links (user_id, created_at);
CREATE INDEX bot_links_pair_idx ON bot_links (user_id, from_bot_id, to_bot_id, created_at);
CREATE INDEX bot_links_from_task_idx ON bot_links (user_id, from_task_id) WHERE from_task_id <> '';
CREATE INDEX bot_links_to_task_idx ON bot_links (user_id, to_task_id) WHERE to_task_id <> '';
CREATE INDEX bot_links_parent_idx ON bot_links (user_id, parent_link_id) WHERE parent_link_id <> '';

ALTER TABLE messages ADD COLUMN IF NOT EXISTS meta text NOT NULL DEFAULT '';

-- +goose Down
-- messages.meta belongs to 028 (also added here IF NOT EXISTS); 028 Down drops it.
DROP TABLE bot_links;
DROP TABLE channel_members;
