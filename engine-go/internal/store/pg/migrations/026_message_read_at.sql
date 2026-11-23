-- When the running agent read a user message sent mid-run (steer). NULL until then.
-- +goose Up
ALTER TABLE messages ADD COLUMN IF NOT EXISTS read_at timestamptz;

-- +goose Down
ALTER TABLE messages DROP COLUMN IF EXISTS read_at;
