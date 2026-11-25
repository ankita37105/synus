-- +goose Up
-- Routine "Stay quiet" option: always_report = true turns it off (the run must post a result).
ALTER TABLE routines ADD COLUMN IF NOT EXISTS always_report boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE routines DROP COLUMN IF EXISTS always_report;
