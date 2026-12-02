package pg

import (
	"context"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.TaskDismissStore = (*Store)(nil)

// DismissTasks implements contracts.TaskDismissStore.
func (s *Store) DismissTasks(ctx context.Context, userID string, ids []string) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO task_dismissed(user_id, task_id)
		 SELECT $1, id FROM tasks WHERE user_id = $1 AND id = ANY($2::text[])
		 ON CONFLICT DO NOTHING`, userID, ids)
	if err != nil {
		return 0, mapErr("dismiss tasks", err)
	}
	return int(tag.RowsAffected()), nil
}

// ListDismissedTasks implements contracts.TaskDismissStore.
func (s *Store) ListDismissedTasks(ctx context.Context, userID string) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT task_id FROM task_dismissed WHERE user_id = $1`, userID)
	if err != nil {
		return nil, mapErr("list dismissed tasks", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr("scan dismissed task", err)
		}
		out[id] = true
	}
	return out, mapErr("list dismissed tasks", rows.Err())
}
