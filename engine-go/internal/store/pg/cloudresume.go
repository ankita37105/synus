package pg

import (
	"context"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.CloudOrphanStore = (*Store)(nil)

func (s *Store) ListUnfinishedCloudTasks(ctx context.Context, since time.Time, limit int) ([]contracts.Task, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+taskCols+` FROM tasks
		WHERE node_id = 'cloud' AND status IN ('queued', 'running', 'waiting') AND started_at >= $1
		ORDER BY started_at ASC, ord ASC LIMIT $2`, since.UTC(), limit)
	if err != nil {
		return nil, mapErr("list unfinished cloud tasks", err)
	}
	defer rows.Close()
	var out []contracts.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, mapErr("list unfinished cloud tasks", rows.Err())
}
