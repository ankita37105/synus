package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

// ---- events ----

const (
	sqlBumpSeq = `UPDATE user_counters SET last_seq = last_seq + 1 WHERE user_id = $1 RETURNING last_seq`
	// Fallback for users that have no counter row yet; race-safe.
	sqlSeedSeq = `INSERT INTO user_counters(user_id, last_seq) VALUES($1, 1)
		ON CONFLICT (user_id) DO UPDATE SET last_seq = user_counters.last_seq + 1
		RETURNING last_seq`
)

// AppendEvent appends an event and returns its per-user, gap-free, monotonic
// seq_id. The counter UPDATE ... RETURNING and the event INSERT share one
// transaction; the counter row lock serialises concurrent appends of a user so
// commit order always equals seq order (clients can safely resume from a seq).
func (s *Store) AppendEvent(ctx context.Context, userID string, e contracts.SyncEvent) (int64, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	created := e.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	created = created.UTC().Truncate(time.Second)
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, sqlBumpSeq, userID).Scan(&seq)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, sqlSeedSeq, userID).Scan(&seq)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO sync_events(user_id, seq_id, thread_id, kind, payload, created_at) VALUES($1,$2,$3,$4,$5,$6)`,
			userID, seq, e.ThreadID, e.Kind, string(e.Payload), created)
		return err
	})
	if err != nil {
		return 0, mapErr("append event", err)
	}
	return seq, nil
}

// EventsSince replays the user's events with seq_id > sinceSeq in cursor order.
func (s *Store) EventsSince(ctx context.Context, userID string, sinceSeq int64) ([]contracts.SyncEvent, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT seq_id, thread_id, kind, payload, created_at
		 FROM sync_events WHERE user_id = $1 AND seq_id > $2 ORDER BY seq_id ASC`, userID, sinceSeq)
	if err != nil {
		return nil, mapErr("events since", err)
	}
	defer rows.Close()
	var out []contracts.SyncEvent
	for rows.Next() {
		var (
			e       contracts.SyncEvent
			payload string
			cr      time.Time
		)
		if err := rows.Scan(&e.SeqID, &e.ThreadID, &e.Kind, &payload, &cr); err != nil {
			return nil, mapErr("scan event", err)
		}
		e.Payload = []byte(payload)
		e.CreatedAt = cr.UTC()
		out = append(out, e)
	}
	return out, mapErr("events since", rows.Err())
}

// HeadSeq returns the user's highest seq_id (0 when the log is empty).
func (s *Store) HeadSeq(ctx context.Context, userID string) (int64, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(MAX(seq_id), 0) FROM sync_events WHERE user_id = $1`, userID).Scan(&n)
	return n, mapErr("head seq", err)
}

// ---- threads ----

const threadSel = `id, title, node_id, project_id, created_at, GREATEST(updated_at, created_at),
	bot_id, kind, summary, session_epoch, last_preview`

func scanThread(r pgx.Row, userID string) (contracts.Thread, error) {
	var (
		t       contracts.Thread
		cr, upd time.Time
	)
	if err := r.Scan(&t.ID, &t.Title, &t.NodeID, &t.ProjectID, &cr, &upd,
		&t.BotID, &t.Kind, &t.Summary, &t.SessionEpoch, &t.LastPreview); err != nil {
		return contracts.Thread{}, mapErr("scan thread", err)
	}
	t.UserID = userID
	t.CreatedAt, t.UpdatedAt = cr.UTC(), upd.UTC()
	return t, nil
}

// CreateThread inserts a thread. A missing ID/timestamp is filled in.
func (s *Store) CreateThread(ctx context.Context, userID string, t contracts.Thread) (contracts.Thread, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Thread{}, err
	}
	if t.ID == "" {
		t.ID = newID()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	t.CreatedAt = t.CreatedAt.UTC().Truncate(time.Second)
	t.UpdatedAt = t.CreatedAt
	t.UserID = userID
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO threads(user_id, id, title, node_id, project_id, created_at, updated_at,
		   bot_id, kind, summary, session_epoch, last_preview) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		userID, t.ID, t.Title, t.NodeID, t.ProjectID, t.CreatedAt, t.UpdatedAt,
		t.BotID, t.Kind, t.Summary, t.SessionEpoch, t.LastPreview); err != nil {
		return contracts.Thread{}, mapErr("create thread", err)
	}
	return t, nil
}

// ListThreads returns the user's threads, most recently updated first.
func (s *Store) ListThreads(ctx context.Context, userID string) ([]contracts.Thread, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+threadSel+` FROM threads WHERE user_id = $1
		 ORDER BY GREATEST(updated_at, created_at) DESC, ord DESC`, userID)
	if err != nil {
		return nil, mapErr("list threads", err)
	}
	defer rows.Close()
	var out []contracts.Thread
	for rows.Next() {
		t, err := scanThread(rows, userID)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, mapErr("list threads", rows.Err())
}

// GetThread returns one thread of the user.
func (s *Store) GetThread(ctx context.Context, userID, threadID string) (contracts.Thread, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Thread{}, err
	}
	return scanThread(s.pool.QueryRow(ctx,
		`SELECT `+threadSel+` FROM threads WHERE user_id = $1 AND id = $2`, userID, threadID), userID)
}

// DeleteThread removes a thread with its messages, chunks and sync events in one
// transaction. The per-user seq counter is untouched (cursors stay monotonic).
func (s *Store) DeleteThread(ctx context.Context, userID, threadID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM threads WHERE user_id = $1 AND id = $2`, userID, threadID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return contracts.ErrNotFound
		}
		for _, q := range []string{
			`DELETE FROM messages      WHERE user_id = $1 AND thread_id = $2`,
			`DELETE FROM memory_chunks WHERE user_id = $1 AND thread_id = $2`,
			`DELETE FROM sync_events   WHERE user_id = $1 AND thread_id = $2`,
		} {
			if _, err := tx.Exec(ctx, q, userID, threadID); err != nil {
				return err
			}
		}
		// The thread's shared memories (with their graph rows) and notes boards.
		return deleteThreadMemory(ctx, tx, userID, threadID)
	})
	return mapErr("delete thread", err)
}

// ListMessages returns a thread's messages oldest-first; ErrNotFound if the
// thread does not exist.
func (s *Store) ListMessages(ctx context.Context, userID, threadID string) ([]contracts.Message, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	var one int
	if err := s.pool.QueryRow(ctx,
		`SELECT 1 FROM threads WHERE user_id = $1 AND id = $2`, userID, threadID).Scan(&one); err != nil {
		return nil, mapErr("list messages", err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, thread_id, role, content, task_id, created_at, read_at, author_kind, author_bot_id, meta FROM messages
		 WHERE user_id = $1 AND thread_id = $2 ORDER BY created_at ASC, ord ASC`, userID, threadID)
	if err != nil {
		return nil, mapErr("list messages", err)
	}
	defer rows.Close()
	var out []contracts.Message
	for rows.Next() {
		var (
			m  contracts.Message
			cr time.Time
			ra *time.Time
		)
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.Role, &m.Content, &m.TaskID, &cr, &ra, &m.AuthorKind, &m.AuthorBotID, &m.Meta); err != nil {
			return nil, mapErr("scan message", err)
		}
		m.CreatedAt = cr.UTC()
		if ra != nil {
			t := ra.UTC()
			m.ReadAt = &t
		}
		out = append(out, m)
	}
	return out, mapErr("list messages", rows.Err())
}

// SaveMessage upserts a message (created_at is kept on update) and bumps the
// thread's updated_at.
func (s *Store) SaveMessage(ctx context.Context, userID string, m contracts.Message) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if m.ID == "" {
		m.ID = newID()
	}
	created := m.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	created = created.UTC().Truncate(time.Second)
	// An existing id may only be rewritten in place: a different thread, role or
	// task means the caller is trying to hijack another message.
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO messages(user_id, id, thread_id, role, content, task_id, created_at, author_kind, author_bot_id, meta)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		 ON CONFLICT (user_id, id) DO UPDATE SET content = EXCLUDED.content
		 WHERE messages.thread_id = EXCLUDED.thread_id AND messages.role = EXCLUDED.role
		   AND messages.task_id = EXCLUDED.task_id`,
		userID, m.ID, m.ThreadID, m.Role, m.Content, m.TaskID, created, m.AuthorKind, m.AuthorBotID, clipBytes(m.Meta, contracts.MaxMessageMeta))
	if err != nil {
		return mapErr("save message", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("store: save message: %w: id belongs to another message", contracts.ErrConflict)
	}
	// Best effort, like the SQLite store.
	_, _ = s.pool.Exec(ctx,
		`UPDATE threads SET updated_at = $3 WHERE user_id = $1 AND id = $2 AND updated_at < $3`,
		userID, m.ThreadID, created)
	if m.Role == "user" || m.Role == "assistant" {
		if p := contracts.PreviewLine(m.Content); p != "" {
			_, _ = s.pool.Exec(ctx, `UPDATE threads SET last_preview = $3 WHERE user_id = $1 AND id = $2`,
				userID, m.ThreadID, p)
		}
	}
	return nil
}

// SetThreadSession records a DM rollover (session_epoch + summary).
func (s *Store) SetThreadSession(ctx context.Context, userID, threadID string, epoch int, summary string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE threads SET session_epoch = $3, summary = $4 WHERE user_id = $1 AND id = $2`,
		userID, threadID, epoch, contracts.ClipSummary(summary))
	if err != nil {
		return mapErr("set thread session", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// SetThreadPreview sets the thread's sidebar preview line.
func (s *Store) SetThreadPreview(ctx context.Context, userID, threadID, preview string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE threads SET last_preview = $3 WHERE user_id = $1 AND id = $2`,
		userID, threadID, contracts.PreviewLine(preview))
	if err != nil {
		return mapErr("set thread preview", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// MarkMessagesRead stamps read_at on unread user messages of (threadID, taskID)
// among ids and returns the ids it marked; anything else is ignored.
func (s *Store) MarkMessagesRead(ctx context.Context, userID, threadID, taskID string, ids []string, at time.Time) ([]string, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if len(ids) == 0 || taskID == "" {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`UPDATE messages SET read_at = $5
		 WHERE user_id = $1 AND thread_id = $2 AND task_id = $3 AND role = 'user' AND read_at IS NULL AND id = ANY($4)
		 RETURNING id`, userID, threadID, taskID, ids, at.UTC())
	if err != nil {
		return nil, mapErr("mark messages read", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr("scan message id", err)
		}
		out = append(out, id)
	}
	return out, mapErr("mark messages read", rows.Err())
}
