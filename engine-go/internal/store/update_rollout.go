package store

// update_rollout.go keeps the update scheduler's staged-rollout state (one JSON
// row). The table is created lazily (pattern: admin.go); the Postgres twin is
// migration 018_update_canary.sql.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const schemaUpdateRollout = `
CREATE TABLE IF NOT EXISTS update_rollout(
  id         INTEGER PRIMARY KEY CHECK (id = 1),
  state      TEXT NOT NULL DEFAULT '{}',
  updated_at INTEGER NOT NULL DEFAULT 0
);`

// GetUpdateRollout returns the JSON rollout state ("" when none).
func (s *Store) GetUpdateRollout(ctx context.Context) (string, error) {
	if _, err := s.control.ExecContext(ctx, schemaUpdateRollout); err != nil {
		return "", fmt.Errorf("store: update rollout schema: %w", err)
	}
	var st string
	err := s.control.QueryRowContext(ctx, `SELECT state FROM update_rollout WHERE id = 1`).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return st, err
}

// SaveUpdateRollout stores the JSON rollout state.
func (s *Store) SaveUpdateRollout(ctx context.Context, state string) error {
	if _, err := s.control.ExecContext(ctx, schemaUpdateRollout); err != nil {
		return fmt.Errorf("store: update rollout schema: %w", err)
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO update_rollout(id, state, updated_at) VALUES(1,?,?)
		 ON CONFLICT(id) DO UPDATE SET state=excluded.state, updated_at=excluded.updated_at`,
		state, time.Now().Unix())
	return err
}
