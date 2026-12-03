package store

import (
	"context"
	"fmt"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.CloudOrphanStore = (*Store)(nil)

func (s *Store) ListUnfinishedCloudTasks(ctx context.Context, since time.Time, limit int) ([]contracts.Task, error) {
	rows, err := s.control.QueryContext(ctx, `SELECT `+taskCols+` FROM tasks
		WHERE node_id = 'cloud' AND status IN ('queued', 'running', 'waiting') AND started_at >= ?
		ORDER BY started_at ASC, rowid ASC LIMIT ?`, since.Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("store: list unfinished cloud tasks: %w", err)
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
	return out, rows.Err()
}
