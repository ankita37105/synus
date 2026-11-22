package pg

import (
	"context"
	"strings"
	"time"
)

// ToolModels lists the (model key id, model) pairs of the user's tasks that
// ran at least one tool step, most used first (see store.Store.ToolModels).
func (s *Store) ToolModels(ctx context.Context, userID string) ([][2]string, error) {
	_, out, err := s.toolModelCounts(ctx, userID)
	return out, err
}

// ToolModelCounts is ToolModels with the number of tool-running tasks of each
// exact (key id, model) pair.
func (s *Store) ToolModelCounts(ctx context.Context, userID string) (map[[2]string]int, error) {
	counts, _, err := s.toolModelCounts(ctx, userID)
	return counts, err
}

func (s *Store) toolModelCounts(ctx context.Context, userID string) (map[[2]string]int, [][2]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT model_secret_id, model, count(*) AS n FROM tasks
		 WHERE user_id = $1 AND steps_done > 0 AND model <> ''
		 GROUP BY model_secret_id, model ORDER BY n DESC LIMIT 200`, userID)
	if err != nil {
		return nil, nil, mapErr("tool models", err)
	}
	defer rows.Close()
	counts := map[[2]string]int{}
	var out [][2]string
	for rows.Next() {
		var p [2]string
		var n int64
		if err := rows.Scan(&p[0], &p[1], &n); err != nil {
			return nil, nil, mapErr("scan tool models", err)
		}
		counts[p] = int(n)
		out = append(out, p)
	}
	return counts, out, mapErr("tool models", rows.Err())
}

// MarkToolsUnreliable records one "did not make real tool calls" signal for
// the exact (secretID, model) pair (see store.Store.MarkToolsUnreliable;
// table model_tool_marks, migration 023).
func (s *Store) MarkToolsUnreliable(ctx context.Context, userID, secretID, model, reason string) error {
	model = strings.TrimSpace(model)
	if userID == "" || model == "" || len(model) > 256 || len(secretID) > 128 {
		return nil
	}
	if len(reason) > 64 {
		reason = reason[:64]
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO model_tool_marks(user_id, secret_id, model, reason, count, last_seen) VALUES($1,$2,$3,$4,1,$5)
		 ON CONFLICT (user_id, secret_id, model) DO UPDATE SET count = model_tool_marks.count + 1,
		   reason = EXCLUDED.reason, last_seen = EXCLUDED.last_seen`,
		userID, secretID, model, reason, time.Now().Unix())
	return mapErr("mark tools unreliable", err)
}

// UnreliableToolModels returns the user's marks last seen at or after since:
// exact (secret id, model) -> count.
func (s *Store) UnreliableToolModels(ctx context.Context, userID string, since time.Time) (map[[2]string]int, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT secret_id, model, count FROM model_tool_marks WHERE user_id = $1 AND last_seen >= $2 LIMIT 500`,
		userID, since.Unix())
	if err != nil {
		return nil, mapErr("unreliable tool models", err)
	}
	defer rows.Close()
	out := map[[2]string]int{}
	for rows.Next() {
		var p [2]string
		var n int64
		if err := rows.Scan(&p[0], &p[1], &n); err != nil {
			return nil, mapErr("scan unreliable tool models", err)
		}
		out[p] = int(n)
	}
	return out, mapErr("unreliable tool models", rows.Err())
}
