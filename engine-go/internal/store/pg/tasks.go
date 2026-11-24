package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

const taskCols = `id, user_id, thread_id, node_id, title, status, mode, model, started_at, finished_at, steps_done, error,
	project_id, parent_task_id, model_secret_id, prompt, summary, bot_id, origin, hop`

func scanTask(r pgx.Row) (contracts.Task, error) {
	var (
		t   contracts.Task
		st  time.Time
		fin *time.Time
	)
	if err := r.Scan(&t.ID, &t.UserID, &t.ThreadID, &t.NodeID, &t.Title, &t.Status, &t.Mode, &t.Model,
		&st, &fin, &t.StepsDone, &t.Error,
		&t.ProjectID, &t.ParentTaskID, &t.ModelSecretID, &t.Prompt, &t.Summary, &t.BotID, &t.Origin, &t.Hop); err != nil {
		return contracts.Task{}, mapErr("scan task", err)
	}
	t.StartedAt = st.UTC()
	t.FinishedAt = utcOrZero(fin)
	return t, nil
}

// CreateTask inserts a task (default status queued).
func (s *Store) CreateTask(ctx context.Context, t contracts.Task) (contracts.Task, error) {
	if err := validateUserID(t.UserID); err != nil {
		return contracts.Task{}, err
	}
	if t.ID == "" {
		t.ID = newID()
	}
	if t.Status == "" {
		t.Status = contracts.TaskQueued
	}
	if t.StartedAt.IsZero() {
		t.StartedAt = time.Now()
	}
	t.StartedAt = t.StartedAt.UTC().Truncate(time.Second)
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO tasks(`+taskCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
		t.ID, t.UserID, t.ThreadID, t.NodeID, t.Title, t.Status, t.Mode, t.Model,
		t.StartedAt, nullTime(t.FinishedAt), t.StepsDone, t.Error,
		t.ProjectID, t.ParentTaskID, t.ModelSecretID, t.Prompt, t.Summary, t.BotID, t.Origin, t.Hop); err != nil {
		return contracts.Task{}, mapErr("insert task", err)
	}
	return t, nil
}

// GetTask returns the user's task.
func (s *Store) GetTask(ctx context.Context, userID, taskID string) (contracts.Task, error) {
	return scanTask(s.pool.QueryRow(ctx,
		`SELECT `+taskCols+` FROM tasks WHERE id = $1 AND user_id = $2`, taskID, userID))
}

// ListTasks lists newest first (max 500), optionally filtered by status.
func (s *Store) ListTasks(ctx context.Context, userID, status string) ([]contracts.Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks WHERE user_id = $1`
	args := []any{userID}
	if status != "" {
		q += ` AND status = $2`
		args = append(args, status)
	}
	q += ` ORDER BY started_at DESC, ord DESC LIMIT 500`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list tasks", err)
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
	return out, mapErr("list tasks", rows.Err())
}

// UpdateTask applies a patch; status changes follow contracts.ValidTransition.
// The row is locked (FOR UPDATE) so concurrent updates cannot both pass the
// state-machine check against a stale status.
func (s *Store) UpdateTask(ctx context.Context, userID, taskID string, p contracts.TaskPatch) (contracts.Task, error) {
	var out contracts.Task
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanTask(tx.QueryRow(ctx,
			`SELECT `+taskCols+` FROM tasks WHERE id = $1 AND user_id = $2 FOR UPDATE`, taskID, userID))
		if err != nil {
			return err
		}
		if p.IfStatus != nil && cur.Status != *p.IfStatus {
			return fmt.Errorf("%w: task is %s, not %s", contracts.ErrInvalidTransition, cur.Status, *p.IfStatus)
		}
		var sl setList
		if p.Status != nil {
			if !contracts.ValidTransition(cur.Status, *p.Status) {
				return fmt.Errorf("%w: %s -> %s", contracts.ErrInvalidTransition, cur.Status, *p.Status)
			}
			sl.add("status", *p.Status)
		} else if contracts.TaskTerminal(cur.Status) {
			// Terminal tasks keep their final bookkeeping.
			out = cur
			return nil
		}
		if p.StepsDone != nil {
			sl.add("steps_done", *p.StepsDone)
		}
		if p.Error != nil {
			sl.add("error", *p.Error)
		}
		if p.FinishedAt != nil {
			sl.add("finished_at", nullTime(*p.FinishedAt))
		}
		if p.Model != nil {
			sl.add("model", *p.Model)
		}
		if sl.empty() {
			out = cur
			return nil
		}
		q, args := sl.update("tasks", []string{"id", "user_id"}, []any{taskID, userID}, taskCols)
		out, err = scanTask(tx.QueryRow(ctx, q, args...))
		return err
	})
	if err != nil {
		return contracts.Task{}, mapErr("update task", err)
	}
	return out, nil
}
