-- +goose Up
-- A bot may live inside a project (sidebar: Projects > bots + chats). '' = not in a project;
-- the main bot never belongs to one. Plain text like threads.project_id: DeleteProject clears it.
-- SQLite adds the column lazily in store/bots.go.
ALTER TABLE bots ADD COLUMN project_id text NOT NULL DEFAULT '';
CREATE INDEX bots_project_idx ON bots (user_id, project_id) WHERE project_id <> '';

-- +goose Down
DROP INDEX IF EXISTS bots_project_idx;
ALTER TABLE bots DROP COLUMN project_id;
