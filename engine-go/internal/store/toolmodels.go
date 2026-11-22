package store

import (
	"context"
	"fmt"
)

// ToolModels lists the (model key id, model) pairs of the user's tasks that
// ran at least one tool step (steps_done counts the "step" events a run sent),
// most used first. Auto prefers these models: they are proven to drive tools
// for this user. The key id is "" for tasks that did not record one.
func (s *Store) ToolModels(ctx context.Context, userID string) ([][2]string, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT model_secret_id, model, COUNT(*) AS n FROM tasks
		 WHERE user_id = ? AND steps_done > 0 AND model <> ''
		 GROUP BY model_secret_id, model ORDER BY n DESC LIMIT 200`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: tool models: %w", err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var p [2]string
		var n int
		if err := rows.Scan(&p[0], &p[1], &n); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
