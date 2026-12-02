package store

// taskdismiss.go: helper tasks cleared from the sidebar agents tree
// (contracts.TaskDismissStore). The table lives in control.db and is created
// lazily (pattern: reactions.go); tasks themselves are untouched.

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.TaskDismissStore = (*Store)(nil)

const schemaTaskDismissed = `
CREATE TABLE IF NOT EXISTS task_dismissed(
  user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  task_id      TEXT NOT NULL,
  dismissed_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, task_id)
);
`

var (
	taskDismissSchemaDone sync.Map // *Store -> struct{}
	taskDismissSchemaMu   sync.Mutex
)

func (s *Store) taskDismissDB(ctx context.Context) (*sql.DB, error) {
	if _, ok := taskDismissSchemaDone.Load(s); ok {
		return s.control, nil
	}
	taskDismissSchemaMu.Lock()
	defer taskDismissSchemaMu.Unlock()
	if _, ok := taskDismissSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaTaskDismissed); err != nil {
		return nil, fmt.Errorf("store: apply task_dismissed schema: %w", err)
	}
	taskDismissSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// DismissTasks implements contracts.TaskDismissStore.
func (s *Store) DismissTasks(ctx context.Context, userID string, ids []string) (int, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	db, err := s.taskDismissDB(ctx)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	n := 0
	for _, id := range ids {
		if id == "" {
			continue
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO task_dismissed(user_id, task_id, dismissed_at)
			 SELECT ?, id, ? FROM tasks WHERE id = ? AND user_id = ?
			 ON CONFLICT(user_id, task_id) DO NOTHING`, userID, now, id, userID)
		if err != nil {
			return 0, fmt.Errorf("store: dismiss task: %w", err)
		}
		c, _ := res.RowsAffected()
		n += int(c)
	}
	return n, tx.Commit()
}

// ListDismissedTasks implements contracts.TaskDismissStore.
func (s *Store) ListDismissedTasks(ctx context.Context, userID string) (map[string]bool, error) {
	db, err := s.taskDismissDB(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT task_id FROM task_dismissed WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list dismissed tasks: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
