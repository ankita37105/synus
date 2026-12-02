package pg

// search.go: message search for the command palette (contracts.MessageSearchStore).
// ILIKE substring over the user's own messages (user_id is the first PK column, so the
// scan is confined to one user), bounded by limit and the caller's context deadline.
// No trigram index yet: add one in a numbered migration if scans get slow.

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.MessageSearchStore = (*Store)(nil)

// SearchMessages implements contracts.MessageSearchStore.
func (s *Store) SearchMessages(ctx context.Context, userID, q string, limit int) ([]contracts.MessageHit, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	terms := contracts.SearchTerms(q)
	if len(terms) == 0 {
		return []contracts.MessageHit{}, nil
	}
	limit = contracts.ClampSearchLimit(limit)
	args := []any{userID}
	var conds []string
	for _, t := range terms {
		args = append(args, "%"+contracts.EscapeLike(t)+"%")
		conds = append(conds, `m.content ILIKE $`+strconv.Itoa(len(args))+` ESCAPE '\'`)
	}
	args = append(args, limit)
	// A transaction so SET LOCAL scopes the server-side timeout to this query only.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, mapErr("search messages", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '4s'`); err != nil {
		return nil, mapErr("search messages", err)
	}
	rows, err := tx.Query(ctx,
		`SELECT m.id, m.thread_id, t.title, t.kind, t.bot_id, m.author_bot_id, m.role, m.content, m.created_at
		 FROM messages m JOIN threads t ON t.user_id = m.user_id AND t.id = m.thread_id
		 WHERE m.user_id = $1 AND m.role IN ('user','assistant') AND `+strings.Join(conds, " AND ")+`
		 ORDER BY m.created_at DESC, m.ord DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, mapErr("search messages", err)
	}
	defer rows.Close()
	out := []contracts.MessageHit{}
	for rows.Next() {
		var h contracts.MessageHit
		var authorBot, content string
		var at time.Time
		if err := rows.Scan(&h.MessageID, &h.ThreadID, &h.ThreadTitle, &h.ThreadKind, &h.BotID, &authorBot, &h.Role, &content, &at); err != nil {
			return nil, mapErr("scan search hit", err)
		}
		if h.BotID == "" {
			h.BotID = authorBot
		}
		h.Snippet, h.Matches = contracts.BuildSnippet(content, terms)
		h.CreatedAt = at.UTC()
		out = append(out, h)
	}
	return out, mapErr("search messages", rows.Err())
}
