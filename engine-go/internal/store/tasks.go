package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

const taskCols = `id, user_id, thread_id, node_id, title, status, mode, model, started_at, finished_at, steps_done, error,
	project_id, parent_task_id, model_secret_id, prompt, summary, bot_id, origin, hop`

func scanTask(r rowScanner) (contracts.Task, error) {
	var (
		t       contracts.Task
		st, fin int64
	)
	err := r.Scan(&t.ID, &t.UserID, &t.ThreadID, &t.NodeID, &t.Title, &t.Status, &t.Mode, &t.Model,
		&st, &fin, &t.StepsDone, &t.Error,
		&t.ProjectID, &t.ParentTaskID, &t.ModelSecretID, &t.Prompt, &t.Summary, &t.BotID, &t.Origin, &t.Hop)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Task{}, ErrNotFound
	}
	if err != nil {
		return contracts.Task{}, err
	}
	t.StartedAt = time.Unix(st, 0).UTC()
	if fin > 0 {
		t.FinishedAt = time.Unix(fin, 0).UTC()
	}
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
		t.StartedAt = time.Now().UTC()
	}
	t.StartedAt = t.StartedAt.Truncate(time.Second)
	var fin int64
	if !t.FinishedAt.IsZero() {
		fin = t.FinishedAt.Unix()
	}
	if _, err := s.control.ExecContext(ctx,
		`INSERT INTO tasks(`+taskCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.UserID, t.ThreadID, t.NodeID, t.Title, t.Status, t.Mode, t.Model,
		t.StartedAt.Unix(), fin, t.StepsDone, t.Error,
		t.ProjectID, t.ParentTaskID, t.ModelSecretID, t.Prompt, t.Summary, t.BotID, t.Origin, t.Hop); err != nil {
		return contracts.Task{}, fmt.Errorf("store: insert task: %w", err)
	}
	return t, nil
}

// GetTask returns the user's task.
func (s *Store) GetTask(ctx context.Context, userID, taskID string) (contracts.Task, error) {
	return scanTask(s.control.QueryRowContext(ctx,
		`SELECT `+taskCols+` FROM tasks WHERE id = ? AND user_id = ?`, taskID, userID))
}

// ListTasks lists newest first, optionally filtered by status.
func (s *Store) ListTasks(ctx context.Context, userID, status string) ([]contracts.Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks WHERE user_id = ?`
	args := []any{userID}
	if status != "" {
		q += ` AND status = ?`
		args = append(args, status)
	}
	q += ` ORDER BY started_at DESC, rowid DESC LIMIT 500`
	rows, err := s.control.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list tasks: %w", err)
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

// UpdateTask applies a patch; status changes follow contracts.ValidTransition.
func (s *Store) UpdateTask(ctx context.Context, userID, taskID string, p contracts.TaskPatch) (contracts.Task, error) {
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Task{}, err
	}
	defer tx.Rollback()
	cur, err := scanTask(tx.QueryRowContext(ctx,
		`SELECT `+taskCols+` FROM tasks WHERE id = ? AND user_id = ?`, taskID, userID))
	if err != nil {
		return contracts.Task{}, err
	}
	if p.IfStatus != nil && cur.Status != *p.IfStatus {
		return contracts.Task{}, fmt.Errorf("%w: task is %s, not %s", contracts.ErrInvalidTransition, cur.Status, *p.IfStatus)
	}
	var sets []string
	var args []any
	add := func(col string, v any) {
		sets = append(sets, col+" = ?")
		args = append(args, v)
	}
	if p.Status != nil {
		if !contracts.ValidTransition(cur.Status, *p.Status) {
			return contracts.Task{}, fmt.Errorf("%w: %s -> %s", contracts.ErrInvalidTransition, cur.Status, *p.Status)
		}
		add("status", *p.Status)
	} else if contracts.TaskTerminal(cur.Status) {
		// Terminal tasks keep their final bookkeeping.
		return cur, nil
	}
	if p.StepsDone != nil {
		add("steps_done", *p.StepsDone)
	}
	if p.Error != nil {
		add("error", *p.Error)
	}
	if p.FinishedAt != nil {
		add("finished_at", p.FinishedAt.Unix())
	}
	if p.Model != nil {
		add("model", *p.Model)
	}
	if len(sets) == 0 {
		return cur, nil
	}
	args = append(args, taskID, userID)
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...); err != nil {
		return contracts.Task{}, fmt.Errorf("store: update task: %w", err)
	}
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskCols+` FROM tasks WHERE id = ?`, taskID))
	if err != nil {
		return contracts.Task{}, err
	}
	return t, tx.Commit()
}

// SetTaskSummary stores the node-reported summary (also on finished tasks).
func (s *Store) SetTaskSummary(ctx context.Context, userID, taskID, summary string) (contracts.Task, error) {
	res, err := s.control.ExecContext(ctx, `UPDATE tasks SET summary = ? WHERE id = ? AND user_id = ?`, summary, taskID, userID)
	if err != nil {
		return contracts.Task{}, fmt.Errorf("store: set task summary: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Task{}, ErrNotFound
	}
	return s.GetTask(ctx, userID, taskID)
}

// ClaimNextProjectTask starts the oldest queued task of the project whose
// thread has no running/waiting task, while fewer than the project's
// max_parallel tasks are running or waiting (docs/autonomy-contract.md 6.2).
// Tasks with an empty thread id never block each other.
func (s *Store) ClaimNextProjectTask(ctx context.Context, userID, projectID string) (contracts.Task, bool, error) {
	if projectID == "" {
		return contracts.Task{}, false, nil
	}
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Task{}, false, err
	}
	defer tx.Rollback()
	maxPar := contracts.ProjectMaxParallelDefault
	switch err := tx.QueryRowContext(ctx,
		`SELECT max_parallel FROM projects WHERE id = ? AND user_id = ?`, projectID, userID).Scan(&maxPar); {
	case errors.Is(err, sql.ErrNoRows):
		// Detached / deleted project: keep the historic one-at-a-time lock.
		maxPar = 1
	case err != nil:
		return contracts.Task{}, false, err
	}
	maxPar = contracts.ClampProjectMaxParallel(maxPar)
	var active int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tasks WHERE user_id = ? AND project_id = ? AND status IN ('running','waiting')`,
		userID, projectID).Scan(&active); err != nil {
		return contracts.Task{}, false, err
	}
	if active >= maxPar {
		return contracts.Task{}, false, nil
	}
	t, err := scanTask(tx.QueryRowContext(ctx,
		`SELECT `+taskCols+` FROM tasks q WHERE q.user_id = ? AND q.project_id = ? AND q.status = 'queued'
		   AND (q.thread_id = '' OR NOT EXISTS (
		     SELECT 1 FROM tasks a WHERE a.user_id = q.user_id AND a.project_id = q.project_id
		       AND a.thread_id = q.thread_id AND a.status IN ('running','waiting')))
		 ORDER BY q.rowid ASC LIMIT 1`,
		userID, projectID))
	if errors.Is(err, ErrNotFound) {
		return contracts.Task{}, false, nil
	}
	if err != nil {
		return contracts.Task{}, false, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE tasks SET status = 'running' WHERE id = ? AND user_id = ? AND status = 'queued'`, t.ID, userID)
	if err != nil {
		return contracts.Task{}, false, fmt.Errorf("store: claim task: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Task{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return contracts.Task{}, false, err
	}
	t.Status = contracts.TaskRunning
	return t, true, nil
}

// ActiveProjectTask returns the running/waiting task holding the project lock.
func (s *Store) ActiveProjectTask(ctx context.Context, userID, projectID string) (contracts.Task, bool, error) {
	if projectID == "" {
		return contracts.Task{}, false, nil
	}
	t, err := scanTask(s.control.QueryRowContext(ctx,
		`SELECT `+taskCols+` FROM tasks WHERE user_id = ? AND project_id = ? AND status IN ('running','waiting')
		 ORDER BY rowid ASC LIMIT 1`, userID, projectID))
	if errors.Is(err, ErrNotFound) {
		return contracts.Task{}, false, nil
	}
	return t, err == nil, err
}

func (s *Store) queryTasks(ctx context.Context, q string, args ...any) ([]contracts.Task, error) {
	rows, err := s.control.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list tasks: %w", err)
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

// ListProjectTasks returns the project's tasks oldest first.
func (s *Store) ListProjectTasks(ctx context.Context, userID, projectID, status string) ([]contracts.Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks WHERE user_id = ? AND project_id = ?`
	args := []any{userID, projectID}
	if status != "" {
		q += ` AND status = ?`
		args = append(args, status)
	}
	return s.queryTasks(ctx, q+` ORDER BY rowid ASC LIMIT 500`, args...)
}

// ListChildTasks returns the tasks delegated by parentID, oldest first.
func (s *Store) ListChildTasks(ctx context.Context, userID, parentID string) ([]contracts.Task, error) {
	if parentID == "" {
		return nil, nil
	}
	return s.queryTasks(ctx,
		`SELECT `+taskCols+` FROM tasks WHERE user_id = ? AND parent_task_id = ? ORDER BY rowid ASC LIMIT 500`, userID, parentID)
}

// ListActiveChildTasks returns the parent's non-terminal children, oldest first.
func (s *Store) ListActiveChildTasks(ctx context.Context, userID, parentID string) ([]contracts.Task, error) {
	if parentID == "" {
		return nil, nil
	}
	return s.queryTasks(ctx,
		`SELECT `+taskCols+` FROM tasks WHERE user_id = ? AND parent_task_id = ? AND status NOT IN ('done','failed','stopped') ORDER BY rowid ASC`, userID, parentID)
}

// RunningTasksByNode counts the tasks currently loading each node.
func (s *Store) RunningTasksByNode(ctx context.Context, userID string) (map[string]int, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT node_id, COUNT(*) FROM tasks WHERE user_id = ?
		 AND (status IN ('running','waiting') OR (status = 'queued' AND project_id = ''))
		 GROUP BY node_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: running tasks: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var n string
		var c int
		if err := rows.Scan(&n, &c); err != nil {
			return nil, err
		}
		out[n] = c
	}
	return out, rows.Err()
}

// ClearTaskProject detaches the project from its tasks.
func (s *Store) ClearTaskProject(ctx context.Context, userID, projectID string) error {
	if _, err := s.control.ExecContext(ctx, `UPDATE tasks SET project_id = '' WHERE user_id = ? AND project_id = ?`, userID, projectID); err != nil {
		return fmt.Errorf("store: detach tasks: %w", err)
	}
	return nil
}
