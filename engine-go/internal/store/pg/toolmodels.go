package pg

import "context"

// ToolModels lists the (model key id, model) pairs of the user's tasks that
// ran at least one tool step, most used first (see store.Store.ToolModels).
func (s *Store) ToolModels(ctx context.Context, userID string) ([][2]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT model_secret_id, model, count(*) AS n FROM tasks
		 WHERE user_id = $1 AND steps_done > 0 AND model <> ''
		 GROUP BY model_secret_id, model ORDER BY n DESC LIMIT 200`, userID)
	if err != nil {
		return nil, mapErr("tool models", err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var p [2]string
		var n int64
		if err := rows.Scan(&p[0], &p[1], &n); err != nil {
			return nil, mapErr("scan tool models", err)
		}
		out = append(out, p)
	}
	return out, mapErr("tool models", rows.Err())
}
