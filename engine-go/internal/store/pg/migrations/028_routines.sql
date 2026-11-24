-- +goose Up
-- Phase 2: routines (hub-owned scheduled jobs of a bot), their runs, webhook
-- triggers and trigger events; per-bot LLM usage; structured message meta.
-- Times in these tables are unix milliseconds (bigint), like thread_missions.

CREATE TABLE routines (
  id              text PRIMARY KEY,
  user_id         text    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  bot_id          text    NOT NULL DEFAULT '',
  name            text    NOT NULL DEFAULT '',
  instruction     text    NOT NULL DEFAULT '',
  schedules       text    NOT NULL DEFAULT '[]',
  enabled         boolean NOT NULL DEFAULT false,
  created_by      text    NOT NULL DEFAULT 'user',
  created_task_id text    NOT NULL DEFAULT '',
  thread_id       text    NOT NULL DEFAULT '',
  next_run_at     bigint  NOT NULL DEFAULT 0,
  last_run_at     bigint  NOT NULL DEFAULT 0,
  legacy_node_id  text    NOT NULL DEFAULT '',
  legacy_job_id   text    NOT NULL DEFAULT '',
  created_at      bigint  NOT NULL DEFAULT 0,
  updated_at      bigint  NOT NULL DEFAULT 0
);
CREATE INDEX routines_due_idx ON routines (enabled, next_run_at);
CREATE INDEX routines_bot_idx ON routines (user_id, bot_id);

CREATE TABLE routine_runs (
  id            text PRIMARY KEY,
  routine_id    text    NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  user_id       text    NOT NULL,
  bot_id        text    NOT NULL DEFAULT '',
  kind          text    NOT NULL DEFAULT 'scheduled',
  trigger_id    text    NOT NULL DEFAULT '',
  event_id      text    NOT NULL DEFAULT '',
  task_id       text    NOT NULL DEFAULT '',
  state         text    NOT NULL DEFAULT 'running',
  outcome       text    NOT NULL DEFAULT '',
  summary       text    NOT NULL DEFAULT '',
  quiet         boolean NOT NULL DEFAULT false,
  scheduled_for bigint  NOT NULL DEFAULT 0,
  started_at    bigint  NOT NULL DEFAULT 0,
  finished_at   bigint  NOT NULL DEFAULT 0
);
CREATE INDEX routine_runs_routine_idx ON routine_runs (user_id, routine_id, started_at);
CREATE INDEX routine_runs_state_idx   ON routine_runs (state, started_at);
CREATE INDEX routine_runs_task_idx    ON routine_runs (user_id, task_id);

CREATE TABLE triggers (
  id            text PRIMARY KEY,
  user_id       text    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  routine_id    text    NOT NULL REFERENCES routines(id) ON DELETE CASCADE,
  kind          text    NOT NULL DEFAULT 'webhook',
  name          text    NOT NULL DEFAULT '',
  token_hash    text    NOT NULL UNIQUE,
  token_hint    text    NOT NULL DEFAULT '',
  secret        text    NOT NULL DEFAULT '',
  enabled       boolean NOT NULL DEFAULT true,
  per_hour      integer NOT NULL DEFAULT 30,
  last_fired_at bigint  NOT NULL DEFAULT 0,
  created_at    bigint  NOT NULL DEFAULT 0,
  updated_at    bigint  NOT NULL DEFAULT 0
);
CREATE INDEX triggers_routine_idx ON triggers (user_id, routine_id);

CREATE TABLE trigger_events (
  id          text PRIMARY KEY,
  trigger_id  text   NOT NULL REFERENCES triggers(id) ON DELETE CASCADE,
  user_id     text   NOT NULL,
  dedupe_key  text   NOT NULL DEFAULT '',
  status      text   NOT NULL DEFAULT 'accepted',
  run_id      text   NOT NULL DEFAULT '',
  payload     text   NOT NULL DEFAULT '',
  received_at bigint NOT NULL DEFAULT 0
);
-- Race-safe dedupe: one accepted event per (trigger, delivery key).
CREATE UNIQUE INDEX trigger_events_dedupe_idx ON trigger_events (trigger_id, dedupe_key)
  WHERE status = 'accepted' AND dedupe_key <> '';
CREATE INDEX trigger_events_recv_idx ON trigger_events (trigger_id, received_at);

-- Per-bot usage: one row per (user, day, bot); bot_id '' = not attributed.
ALTER TABLE llm_usage_daily ADD COLUMN bot_id     text   NOT NULL DEFAULT '';
ALTER TABLE llm_usage_daily ADD COLUMN tokens_in  bigint NOT NULL DEFAULT 0;
ALTER TABLE llm_usage_daily ADD COLUMN tokens_out bigint NOT NULL DEFAULT 0;
ALTER TABLE llm_usage_daily DROP CONSTRAINT llm_usage_daily_pkey;
ALTER TABLE llm_usage_daily ADD PRIMARY KEY (user_id, day, bot_id);

ALTER TABLE messages ADD COLUMN IF NOT EXISTS meta text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE messages DROP COLUMN IF EXISTS meta;

-- Fold the per-bot rows back into the old (user_id, day) shape.
CREATE TABLE llm_usage_daily_old AS
  SELECT user_id, day, SUM(count)::bigint AS count FROM llm_usage_daily GROUP BY user_id, day;
DROP TABLE llm_usage_daily;
ALTER TABLE llm_usage_daily_old RENAME TO llm_usage_daily;
ALTER TABLE llm_usage_daily ALTER COLUMN count SET NOT NULL;
ALTER TABLE llm_usage_daily ALTER COLUMN count SET DEFAULT 0;
ALTER TABLE llm_usage_daily ADD PRIMARY KEY (user_id, day);

DROP TABLE trigger_events;
DROP TABLE triggers;
DROP TABLE routine_runs;
DROP TABLE routines;
