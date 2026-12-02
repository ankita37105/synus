package store

// search.go: message search for the command palette (contracts.MessageSearchStore).
// The per-user vault is private to the user, so a query can only ever see their own
// messages. Substring LIKE (escaped) rather than FTS: palette typing is prefix/partial
// ("deplo"), which FTS tokens do not match, and a user's vault is small. Bounded by limit.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.MessageSearchStore = (*Store)(nil)

// SearchMessages implements contracts.MessageSearchStore.
func (s *Store) SearchMessages(ctx context.Context, userID, q string, limit int) ([]contracts.MessageHit, error) {
	terms := contracts.SearchTerms(q)
	if len(terms) == 0 {
		return []contracts.MessageHit{}, nil
	}
	v, err := s.vault(userID)
	if err != nil {
		return nil, err
	}
	limit = contracts.ClampSearchLimit(limit)
	conds := make([]string, len(terms))
	args := make([]any, 0, len(terms)+1)
	for i, t := range terms {
		conds[i] = `m.content LIKE ? ESCAPE '\'`
		args = append(args, "%"+contracts.EscapeLike(t)+"%")
	}
	args = append(args, limit)
	rows, err := v.ro.QueryContext(ctx,
		`SELECT m.id, m.thread_id, t.title, t.kind, t.bot_id, m.author_bot_id, m.role, m.content, m.created_at
		 FROM messages m JOIN threads t ON t.id = m.thread_id
		 WHERE m.role IN ('user','assistant') AND `+strings.Join(conds, " AND ")+`
		 ORDER BY m.created_at DESC, m.rowid DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: search messages: %w", err)
	}
	defer rows.Close()
	out := []contracts.MessageHit{}
	for rows.Next() {
		var h contracts.MessageHit
		var authorBot, content string
		var at int64
		if err := rows.Scan(&h.MessageID, &h.ThreadID, &h.ThreadTitle, &h.ThreadKind, &h.BotID, &authorBot, &h.Role, &content, &at); err != nil {
			return nil, fmt.Errorf("store: scan search hit: %w", err)
		}
		if h.BotID == "" {
			h.BotID = authorBot
		}
		h.Snippet, h.Matches = contracts.BuildSnippet(content, terms)
		h.CreatedAt = time.Unix(at, 0).UTC()
		out = append(out, h)
	}
	return out, rows.Err()
}
