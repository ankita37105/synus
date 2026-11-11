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

const taskCols = `id, user_id, thread_id, node_id, title, status, mode, model, started_at, finished_at, steps_done, error`

func scanTask(r rowScanner) (contracts.Task, error) {
	var (
		t       contracts.Task
		st, fin int64
	)
	err := r.Scan(&t.ID, &t.UserID, &t.ThreadID, &t.NodeID, &t.Title, &t.Status, &t.Mode, &t.Model,
		&st, &fin, &t.StepsDone, &t.Error)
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
		`INSERT INTO tasks(`+taskCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.UserID, t.ThreadID, t.NodeID, t.Title, t.Status, t.Mode, t.Model,
		t.StartedAt.Unix(), fin, t.StepsDone, t.Error); err != nil {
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
