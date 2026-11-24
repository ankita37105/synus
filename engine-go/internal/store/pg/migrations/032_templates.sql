-- +goose Up
-- Bot templates (Phase 5): saved templates with an optional unlisted share link,
-- and a record of every install. The manifest is the exact shared JSON; it never
-- holds secrets, history or vault references.

CREATE TABLE templates (
  id              text PRIMARY KEY,
  user_id         text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id          text        NOT NULL DEFAULT '',
  name            text        NOT NULL DEFAULT '',
  manifest        text        NOT NULL DEFAULT '',
  link_id         text        NOT NULL DEFAULT '',
  link_created_at timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  ord             bigint GENERATED ALWAYS AS IDENTITY
);
CREATE INDEX templates_user_idx ON templates (user_id, created_at, ord);
CREATE UNIQUE INDEX templates_link_idx ON templates (link_id) WHERE link_id <> '';

CREATE TABLE template_installs (
  id         text PRIMARY KEY,
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id     text        NOT NULL DEFAULT '',
  source     text        NOT NULL DEFAULT '',
  ref        text        NOT NULL DEFAULT '',
  name       text        NOT NULL DEFAULT '',
  skills     text        NOT NULL DEFAULT '[]',
  connectors text        NOT NULL DEFAULT '[]',
  routines   text        NOT NULL DEFAULT '[]',
  created_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY
);
CREATE INDEX template_installs_user_idx ON template_installs (user_id, created_at, ord);
CREATE INDEX template_installs_bot_idx ON template_installs (user_id, bot_id);

-- +goose Down
DROP TABLE template_installs;
DROP TABLE templates;
