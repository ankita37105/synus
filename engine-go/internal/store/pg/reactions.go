package pg

import (
	"context"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.ReactionStore = (*Store)(nil)

// SetReaction implements contracts.ReactionStore.
func (s *Store) SetReaction(ctx context.Context, userID, messageID, emoji string, on bool) (string, error) {
	if err := validateUserID(userID); err != nil {
		return "", err
	}
	if !contracts.ValidReaction(emoji) {
		return "", contracts.ErrReactionInvalid
	}
	var threadID string
	if err := s.pool.QueryRow(ctx, `SELECT thread_id FROM messages WHERE user_id=$1 AND id=$2`,
		userID, messageID).Scan(&threadID); err != nil {
		return "", mapErr("set reaction", err)
	}
	if !on {
		_, err := s.pool.Exec(ctx, `DELETE FROM message_reactions WHERE user_id=$1 AND message_id=$2 AND emoji=$3`,
			userID, messageID, emoji)
		return threadID, mapErr("remove reaction", err)
	}
	// Count and insert in one statement, serialised per (user, message) by an
	// advisory lock, so concurrent requests cannot slip past the cap.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", mapErr("add reaction", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, userID+"/"+messageID); err != nil {
		return "", mapErr("lock reactions", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO message_reactions(user_id, message_id, thread_id, emoji)
		 SELECT $1, $2, $3, $4
		 WHERE (SELECT count(*) FROM message_reactions WHERE user_id=$1 AND message_id=$2 AND emoji<>$4) < $5
		 ON CONFLICT DO NOTHING`,
		userID, messageID, threadID, emoji, contracts.MaxReactionsPerMessage); err != nil {
		return "", mapErr("add reaction", err)
	}
	// Over the cap inserts nothing; tell apart from an existing row.
	var have bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM message_reactions WHERE user_id=$1 AND message_id=$2 AND emoji=$3)`,
		userID, messageID, emoji).Scan(&have); err != nil {
		return "", mapErr("add reaction", err)
	}
	if !have {
		return "", contracts.ErrReactionInvalid
	}
	return threadID, mapErr("add reaction", tx.Commit(ctx))
}

func (s *Store) queryReactions(ctx context.Context, q string, args ...any) (map[string][]contracts.Reaction, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list reactions", err)
	}
	defer rows.Close()
	out := map[string][]contracts.Reaction{}
	for rows.Next() {
		var mid, emoji string
		var count int
		if err := rows.Scan(&mid, &emoji, &count); err != nil {
			return nil, mapErr("scan reaction", err)
		}
		out[mid] = append(out[mid], contracts.Reaction{Emoji: emoji, Count: count, Mine: true})
	}
	return out, mapErr("list reactions", rows.Err())
}

// ListReactions implements contracts.ReactionStore. A user's messages are
// private to them, so every reaction counted here is theirs.
func (s *Store) ListReactions(ctx context.Context, userID, threadID string) (map[string][]contracts.Reaction, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	return s.queryReactions(ctx,
		`SELECT message_id, emoji, count(*) FROM message_reactions WHERE user_id=$1 AND thread_id=$2
		 GROUP BY message_id, emoji ORDER BY min(created_at), emoji`, userID, threadID)
}

// MessageReactions implements contracts.ReactionStore.
func (s *Store) MessageReactions(ctx context.Context, userID, messageID string) ([]contracts.Reaction, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	m, err := s.queryReactions(ctx,
		`SELECT message_id, emoji, count(*) FROM message_reactions WHERE user_id=$1 AND message_id=$2
		 GROUP BY message_id, emoji ORDER BY min(created_at), emoji`, userID, messageID)
	return m[messageID], err
}
