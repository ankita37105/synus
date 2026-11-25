-- +goose Up
-- Per-bot rules, reviewer mode, connector access and the review log (Phase 4).
-- Bots are archived, never deleted, so there is no FK to bots: the stores check
-- that the bot belongs to the user (GetBot) before touching these rows.

CREATE TABLE bot_rules (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id     text        NOT NULL,
  rules      text        NOT NULL DEFAULT '',
  allow      jsonb       NOT NULL DEFAULT '[]',
  block      jsonb       NOT NULL DEFAULT '[]',
  reviewer   text        NOT NULL DEFAULT 'off',
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, bot_id)
);

CREATE TABLE bot_connectors (
  user_id      text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id       text        NOT NULL,
  connector_id text        NOT NULL,
  access       text        NOT NULL DEFAULT 'write',
  updated_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, bot_id, connector_id)
);

CREATE TABLE review_log (
  id          text        PRIMARY KEY,
  user_id     text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id      text        NOT NULL,
  task_id     text        NOT NULL DEFAULT '',
  thread_id   text        NOT NULL DEFAULT '',
  node_id     text        NOT NULL DEFAULT '',
  tool        text        NOT NULL DEFAULT '',
  summary     text        NOT NULL DEFAULT '',
  args_digest text        NOT NULL DEFAULT '',
  verdict     text        NOT NULL,
  source      text        NOT NULL DEFAULT '',
  reason      text        NOT NULL DEFAULT '',
  model       text        NOT NULL DEFAULT '',
  bypass      boolean     NOT NULL DEFAULT false,
  where_      text        NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  ord         bigint GENERATED ALWAYS AS IDENTITY
);
CREATE INDEX review_log_bot_idx ON review_log (user_id, bot_id, created_at DESC, ord DESC);
CREATE INDEX review_log_created_idx ON review_log (created_at);

-- +goose Down
DROP TABLE review_log;
DROP TABLE bot_connectors;
DROP TABLE bot_rules;
