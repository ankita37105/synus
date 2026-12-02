package store

// reactions.go: emoji reactions on messages (contracts.ReactionStore).
// Messages live in the per-user vault; reactions live in control.db, created
// lazily here (pattern: board.go), keyed by (user, message, emoji).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.ReactionStore = (*Store)(nil)

const schemaReactions = `
CREATE TABLE IF NOT EXISTS message_reactions(
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  message_id TEXT NOT NULL,
  thread_id  TEXT NOT NULL,
  emoji      TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, message_id, emoji)
);
CREATE INDEX IF NOT EXISTS idx_message_reactions_thread ON message_reactions(user_id, thread_id);
`

var (
	reactionSchemaDone sync.Map // *Store -> struct{}
	reactionSchemaMu   sync.Mutex
)

func (s *Store) reactionDB(ctx context.Context) (*sql.DB, error) {
	if _, ok := reactionSchemaDone.Load(s); ok {
		return s.control, nil
	}
	reactionSchemaMu.Lock()
	defer reactionSchemaMu.Unlock()
	if _, ok := reactionSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaReactions); err != nil {
		return nil, fmt.Errorf("store: apply reactions schema: %w", err)
	}
	// Fold rows stored before variation selectors were normalized.
	const stripVS = `REPLACE(REPLACE(emoji, char(65039), ''), char(65038), '')`
	if _, err := s.control.ExecContext(ctx,
		`UPDATE OR IGNORE message_reactions SET emoji=`+stripVS+` WHERE emoji LIKE '%'||char(65039)||'%' OR emoji LIKE '%'||char(65038)||'%'`); err != nil {
		return nil, fmt.Errorf("store: normalize reactions: %w", err)
	}
	if _, err := s.control.ExecContext(ctx,
		`DELETE FROM message_reactions WHERE emoji LIKE '%'||char(65039)||'%' OR emoji LIKE '%'||char(65038)||'%'`); err != nil {
		return nil, fmt.Errorf("store: normalize reactions: %w", err)
	}
	reactionSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// deleteThreadReactions drops every reaction on a deleted thread's messages
// (messages are only ever deleted together with their thread).
func (s *Store) deleteThreadReactions(ctx context.Context, userID, threadID string) error {
	db, err := s.reactionDB(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM message_reactions WHERE user_id=? AND thread_id=?`, userID, threadID)
	return err
}

// SetReaction implements contracts.ReactionStore.
func (s *Store) SetReaction(ctx context.Context, userID, messageID, emoji string, on bool) (string, error) {
	if err := validateUserID(userID); err != nil {
		return "", err
	}
	emoji = contracts.NormalizeReaction(emoji)
	if !contracts.ValidReaction(emoji) {
		return "", contracts.ErrReactionInvalid
	}
	v, err := s.vault(userID)
	if err != nil {
		return "", err
	}
	var threadID string
	err = v.ro.QueryRowContext(ctx, `SELECT thread_id FROM messages WHERE id = ?`, messageID).Scan(&threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	db, err := s.reactionDB(ctx)
	if err != nil {
		return "", err
	}
	if !on {
		_, err = db.ExecContext(ctx, `DELETE FROM message_reactions WHERE user_id=? AND message_id=? AND emoji=?`,
			userID, messageID, emoji)
		return threadID, err
	}
	// One statement: the cap check and the insert cannot interleave with
	// another writer. Re-adding an emoji already set is a no-op.
	const ins = `INSERT INTO message_reactions(user_id, message_id, thread_id, emoji, created_at)
		SELECT ?,?,?,?,?
		WHERE (SELECT COUNT(*) FROM message_reactions WHERE user_id=? AND message_id=? AND emoji<>?) < ?
		ON CONFLICT(user_id, message_id, emoji) DO NOTHING`
	var res sql.Result
	for attempt := 0; ; attempt++ {
		res, err = db.ExecContext(ctx, ins, userID, messageID, threadID, emoji, time.Now().Unix(),
			userID, messageID, emoji, contracts.MaxReactionsPerMessage)
		if err == nil || !isSQLiteBusy(err) {
			break
		}
		if attempt >= 4 {
			return "", contracts.ErrReactionBusy
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Duration(25<<attempt) * time.Millisecond):
		}
	}
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Either already set (fine) or refused by the cap.
		var have int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM message_reactions WHERE user_id=? AND message_id=? AND emoji=?`,
			userID, messageID, emoji).Scan(&have); err != nil {
			return "", err
		}
		if have == 0 {
			return "", contracts.ErrReactionInvalid
		}
	}
	return threadID, nil
}

func isSQLiteBusy(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "database is locked") || strings.Contains(m, "sqlite_busy") || strings.Contains(m, "database table is locked")
}

func (s *Store) queryReactions(ctx context.Context, q string, args ...any) (map[string][]contracts.Reaction, error) {
	db, err := s.reactionDB(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]contracts.Reaction{}
	for rows.Next() {
		var mid, emoji string
		var count int
		if err := rows.Scan(&mid, &emoji, &count); err != nil {
			return nil, err
		}
		out[mid] = append(out[mid], contracts.Reaction{Emoji: emoji, Count: count, Mine: true})
	}
	return out, rows.Err()
}

// ListReactions implements contracts.ReactionStore. A user's vault is private
// to them, so every reaction counted here is theirs.
func (s *Store) ListReactions(ctx context.Context, userID, threadID string) (map[string][]contracts.Reaction, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	return s.queryReactions(ctx,
		`SELECT message_id, emoji, COUNT(*) FROM message_reactions WHERE user_id=? AND thread_id=?
		 GROUP BY message_id, emoji ORDER BY MIN(created_at), emoji`, userID, threadID)
}

// MessageReactions implements contracts.ReactionStore.
func (s *Store) MessageReactions(ctx context.Context, userID, messageID string) ([]contracts.Reaction, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	m, err := s.queryReactions(ctx,
		`SELECT message_id, emoji, COUNT(*) FROM message_reactions WHERE user_id=? AND message_id=?
		 GROUP BY message_id, emoji ORDER BY MIN(created_at), emoji`, userID, messageID)
	return m[messageID], err
}
