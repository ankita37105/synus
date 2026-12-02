-- +goose Up
-- The agent's short step list for a mission (<= 12 steps of {title,state,note}).
-- SQLite adds the column lazily in store/missions.go.
ALTER TABLE thread_missions ADD COLUMN plan jsonb NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE thread_missions DROP COLUMN plan;
