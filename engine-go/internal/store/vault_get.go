package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// GetThread returns one thread of the user.
func (s *Store) GetThread(ctx context.Context, userID, threadID string) (contracts.Thread, error) {
	v, err := s.vault(userID)
	if err != nil {
		return contracts.Thread{}, err
	}
	var (
		t       contracts.Thread
		cr, upd int64
	)
	err = v.ro.QueryRowContext(ctx,
		`SELECT id, title, node_id, project_id, created_at, MAX(updated_at, created_at) FROM threads WHERE id = ?`, threadID,
	).Scan(&t.ID, &t.Title, &t.NodeID, &t.ProjectID, &cr, &upd)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Thread{}, ErrNotFound
	}
	if err != nil {
		return contracts.Thread{}, err
	}
	t.UserID = userID
	t.CreatedAt = time.Unix(cr, 0).UTC()
	t.UpdatedAt = time.Unix(upd, 0).UTC()
	return t, nil
}
