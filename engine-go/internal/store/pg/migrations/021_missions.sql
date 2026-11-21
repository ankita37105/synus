-- +goose Up
-- Autonomy (docs/autonomy-contract.md 4.1): thread missions ("keep working"),
-- per-thread settings (Bypass permissions) and per-thread seen marks (unread).
-- All times are unix milliseconds.
CREATE TABLE thread_missions (
  user_id      text    NOT NULL,
  thread_id    text    NOT NULL,
  node_id      text    NOT NULL DEFAULT '',
  goal         text    NOT NULL DEFAULT '',
  state        text    NOT NULL DEFAULT 'active',
  cycle        integer NOT NULL DEFAULT 0,
  cycles_today integer NOT NULL DEFAULT 0,
  day          text    NOT NULL DEFAULT '',
  daily_cap    integer NOT NULL DEFAULT 200,
  next_wake_at bigint  NOT NULL DEFAULT 0,
  idle         integer NOT NULL DEFAULT 0,
  last_report  text    NOT NULL DEFAULT '',
  needs        jsonb   NOT NULL DEFAULT '[]'::jsonb,
  auto         boolean NOT NULL DEFAULT false,
  created_at   bigint  NOT NULL DEFAULT 0,
  updated_at   bigint  NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, thread_id),
  FOREIGN KEY (user_id, thread_id) REFERENCES threads(user_id, id) ON DELETE CASCADE
);
CREATE INDEX thread_missions_due_idx ON thread_missions (next_wake_at) WHERE state = 'active';

CREATE TABLE thread_settings (
  user_id    text    NOT NULL,
  thread_id  text    NOT NULL,
  bypass     boolean NOT NULL DEFAULT false,
  updated_at bigint  NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, thread_id),
  FOREIGN KEY (user_id, thread_id) REFERENCES threads(user_id, id) ON DELETE CASCADE
);

CREATE TABLE thread_seen (
  user_id   text   NOT NULL,
  thread_id text   NOT NULL,
  seq       bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, thread_id),
  FOREIGN KEY (user_id, thread_id) REFERENCES threads(user_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE thread_seen;
DROP TABLE thread_settings;
DROP TABLE thread_missions;
