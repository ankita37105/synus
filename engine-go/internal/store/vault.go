package store

import (
	"context"
	"fmt"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// AppendEvent inserts an append-only sync event into the user's vault and
// returns its auto-incremented seq_id (the sync cursor shared with clients).
func (s *Store) AppendEvent(ctx context.Context, userID string, e contracts.SyncEvent) (int64, error) {
	v, err := s.vault(userID)
	if err != nil {
		return 0, err
	}
	created := e.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	res, err := v.db.ExecContext(ctx,
		`INSERT INTO sync_events(thread_id, kind, payload, created_at) VALUES(?,?,?,?)`,
		e.ThreadID, e.Kind, string(e.Payload), created.Unix(),
	)
	if err != nil {
		return 0, fmt.Errorf("store: append event: %w", err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// EventsSince replays every event with seq_id strictly greater than sinceSeq,
// in cursor order, for incremental client sync.
func (s *Store) EventsSince(ctx context.Context, userID string, sinceSeq int64) ([]contracts.SyncEvent, error) {
	v, err := s.vault(userID)
	if err != nil {
		return nil, err
	}
	rows, err := v.ro.QueryContext(ctx,
		`SELECT seq_id, thread_id, kind, payload, created_at
		 FROM sync_events
		 WHERE seq_id > ?
		 ORDER BY seq_id ASC`,
		sinceSeq,
	)
	if err != nil {
		return nil, fmt.Errorf("store: events since: %w", err)
	}
	defer rows.Close()

	var out []contracts.SyncEvent
	for rows.Next() {
		var (
			e       contracts.SyncEvent
			payload string
			created int64
		)
		if err := rows.Scan(&e.SeqID, &e.ThreadID, &e.Kind, &payload, &created); err != nil {
			return nil, err
		}
		e.Payload = []byte(payload)
		e.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// HeadSeq returns the user's highest seq_id (0 when the log is empty).
func (s *Store) HeadSeq(ctx context.Context, userID string) (int64, error) {
	v, err := s.vault(userID)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := v.ro.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq_id), 0) FROM sync_events`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: head seq: %w", err)
	}
	return n, nil
}

// SaveMessage upserts a chat message into the user's vault.
func (s *Store) SaveMessage(ctx context.Context, userID string, m contracts.Message) error {
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	if m.ID == "" {
		m.ID = newID()
	}
	created := m.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	if m.AuthorKind == "" {
		m.AuthorKind = authorKindForRole(m.Role)
	}
	// An existing id may only be rewritten in place (same thread, role and task).
	res, err := v.db.ExecContext(ctx,
		`INSERT INTO messages(id, thread_id, role, content, task_id, created_at, author_kind, author_bot_id, meta)
		 VALUES(?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET content=excluded.content
		 WHERE messages.thread_id=excluded.thread_id AND messages.role=excluded.role
		   AND messages.task_id=excluded.task_id`,
		m.ID, m.ThreadID, m.Role, m.Content, m.TaskID, created.Unix(), m.AuthorKind, m.AuthorBotID, clipBytes(m.Meta, contracts.MaxMessageMeta),
	)
	if err != nil {
		return fmt.Errorf("store: save message: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: save message: %w: id belongs to another message", contracts.ErrConflict)
	}
	_, _ = v.db.ExecContext(ctx, `UPDATE threads SET updated_at = ? WHERE id = ? AND updated_at < ?`, created.Unix(), m.ThreadID, created.Unix())
	if p := messagePreview(m); p != "" {
		_, _ = v.db.ExecContext(ctx, `UPDATE threads SET last_preview = ? WHERE id = ?`, p, m.ThreadID)
	}
	return nil
}

// authorKindForRole derives Message.AuthorKind from a legacy role.
func authorKindForRole(role string) string {
	switch role {
	case "user":
		return contracts.AuthorUser
	case "assistant":
		return contracts.AuthorBot
	}
	return contracts.AuthorSystem
}

// messagePreview is the one-line sidebar preview for user/assistant messages;
// "" (system rows, blank content) leaves the thread's preview unchanged.
func messagePreview(m contracts.Message) string {
	if m.Role != "user" && m.Role != "assistant" {
		return ""
	}
	return contracts.PreviewLine(m.Content)
}
