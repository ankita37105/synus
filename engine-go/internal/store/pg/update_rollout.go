package pg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// GetUpdateRollout returns the JSON rollout state of the update scheduler ("" when none).
func (s *Store) GetUpdateRollout(ctx context.Context) (string, error) {
	var st string
	err := s.pool.QueryRow(ctx, `SELECT state FROM update_rollout WHERE id = 1`).Scan(&st)
	if err == pgx.ErrNoRows {
		return "", nil
	}
	return st, mapErr("get update rollout", err)
}

// SaveUpdateRollout stores the JSON rollout state.
func (s *Store) SaveUpdateRollout(ctx context.Context, state string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO update_rollout(id, state, updated_at) VALUES(1,$1,$2)
		 ON CONFLICT (id) DO UPDATE SET state = EXCLUDED.state, updated_at = EXCLUDED.updated_at`,
		state, time.Now().Unix())
	return mapErr("save update rollout", err)
}
