package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// CreateThread inserts a thread. A missing ID/timestamp is filled in.
func (s *Store) CreateThread(ctx context.Context, userID string, t contracts.Thread) (contracts.Thread, error) {
	v, err := s.vault(userID)
	if err != nil {
		return contracts.Thread{}, err
	}
	if t.ID == "" {
		t.ID = newID()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now().UTC()
	}
	t.CreatedAt = t.CreatedAt.Truncate(time.Second)
	t.UpdatedAt = t.CreatedAt
	t.UserID = userID
	if _, err := v.db.ExecContext(ctx,
		`INSERT INTO threads(id, title, node_id, project_id, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
		t.ID, t.Title, t.NodeID, t.ProjectID, t.CreatedAt.Unix(), t.UpdatedAt.Unix(),
	); err != nil {
		return contracts.Thread{}, fmt.Errorf("store: create thread: %w", err)
	}
	return t, nil
}

// ListThreads returns the user's threads, most recently updated first.
func (s *Store) ListThreads(ctx context.Context, userID string) ([]contracts.Thread, error) {
	v, err := s.vault(userID)
	if err != nil {
		return nil, err
	}
	rows, err := v.ro.QueryContext(ctx,
		`SELECT id, title, node_id, project_id, created_at, MAX(updated_at, created_at) AS upd
		 FROM threads ORDER BY upd DESC, rowid DESC`)
	if err != nil {
		return nil, fmt.Errorf("store: list threads: %w", err)
	}
	defer rows.Close()
	var out []contracts.Thread
	for rows.Next() {
		var (
			t       contracts.Thread
			cr, upd int64
		)
		if err := rows.Scan(&t.ID, &t.Title, &t.NodeID, &t.ProjectID, &cr, &upd); err != nil {
			return nil, err
		}
		t.UserID = userID
		t.CreatedAt = time.Unix(cr, 0).UTC()
		t.UpdatedAt = time.Unix(upd, 0).UTC()
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteThread removes a thread and everything hanging off it (messages, RAG
// chunks and their index rows, sync events) in one transaction.
func (s *Store) DeleteThread(ctx context.Context, userID, threadID string) error {
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `DELETE FROM threads WHERE id = ?`, threadID)
	if err != nil {
		return fmt.Errorf("store: delete thread: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	stmts := []string{
		`DELETE FROM messages WHERE thread_id = ?`,
		`DELETE FROM fts_chunks WHERE rowid IN (SELECT rowid FROM chunks WHERE thread_id = ?)`,
	}
	if v.vec {
		stmts = append(stmts, `DELETE FROM vec_chunks WHERE rowid IN (SELECT rowid FROM chunks WHERE thread_id = ?)`)
	}
	stmts = append(stmts,
		`DELETE FROM chunks WHERE thread_id = ?`,
		`DELETE FROM sync_events WHERE thread_id = ?`,
	)
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q, threadID); err != nil {
			return fmt.Errorf("store: delete thread data: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Mission, settings and seen rows live in control.db; best effort, they are
	// inert once the thread is gone.
	if err := s.deleteThreadAutonomy(ctx, userID, threadID); err != nil {
		log.Printf("store: %v", err)
	}
	// The thread's shared memories and notes boards (control.db), same rule.
	if err := s.deleteThreadMemory(ctx, userID, threadID); err != nil {
		log.Printf("store: delete memory of thread %s: %v", threadID, err)
	}
	return nil
}

// ListMessages returns a thread's messages oldest-first.
func (s *Store) ListMessages(ctx context.Context, userID, threadID string) ([]contracts.Message, error) {
	v, err := s.vault(userID)
	if err != nil {
		return nil, err
	}
	var one int
	err = v.ro.QueryRowContext(ctx, `SELECT 1 FROM threads WHERE id = ?`, threadID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := v.ro.QueryContext(ctx,
		`SELECT id, thread_id, role, content, task_id, created_at FROM messages
		 WHERE thread_id = ? ORDER BY created_at ASC, rowid ASC`, threadID)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}
	defer rows.Close()
	var out []contracts.Message
	for rows.Next() {
		var (
			m  contracts.Message
			cr int64
		)
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.Role, &m.Content, &m.TaskID, &cr); err != nil {
			return nil, err
		}
		m.CreatedAt = time.Unix(cr, 0).UTC()
		out = append(out, m)
	}
	return out, rows.Err()
}
