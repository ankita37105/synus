package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ToolModels lists the (model key id, model) pairs of the user's tasks that
// ran at least one tool step (steps_done counts the "step" events a run sent),
// most used first. Auto prefers these models: they are proven to drive tools
// for this user. The key id is "" for tasks that did not record one.
func (s *Store) ToolModels(ctx context.Context, userID string) ([][2]string, error) {
	_, out, err := s.toolModelCounts(ctx, userID)
	return out, err
}

// ToolModelCounts is ToolModels with the number of tool-running tasks of each
// exact (key id, model) pair.
func (s *Store) ToolModelCounts(ctx context.Context, userID string) (map[[2]string]int, error) {
	counts, _, err := s.toolModelCounts(ctx, userID)
	return counts, err
}

func (s *Store) toolModelCounts(ctx context.Context, userID string) (map[[2]string]int, [][2]string, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT model_secret_id, model, COUNT(*) AS n FROM tasks
		 WHERE user_id = ? AND steps_done > 0 AND model <> ''
		 GROUP BY model_secret_id, model ORDER BY n DESC LIMIT 200`, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("store: tool models: %w", err)
	}
	defer rows.Close()
	counts := map[[2]string]int{}
	var out [][2]string
	for rows.Next() {
		var p [2]string
		var n int
		if err := rows.Scan(&p[0], &p[1], &n); err != nil {
			return nil, nil, err
		}
		counts[p] = n
		out = append(out, p)
	}
	return counts, out, rows.Err()
}

// ---- unreliable tool models ----
//
// A model (exact id, per key) seen faking tool use (a gateway that runs its own
// hosted tools, so nothing happens on the user's server) gets a per-user mark;
// Auto skips marked models while anything else exists. Model ids are compared
// EXACTLY: two spellings of one model can behave differently at a gateway.

const schemaToolMarks = `
CREATE TABLE IF NOT EXISTS model_tool_marks(
  user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  secret_id TEXT NOT NULL DEFAULT '',
  model     TEXT NOT NULL,
  reason    TEXT NOT NULL DEFAULT '',
  count     INTEGER NOT NULL DEFAULT 0,
  last_seen INTEGER NOT NULL,
  PRIMARY KEY (user_id, secret_id, model)
);
`

var (
	toolMarksDone sync.Map // *Store -> struct{}
	toolMarksMu   sync.Mutex
)

func (s *Store) toolMarksSchema(ctx context.Context) error {
	if _, ok := toolMarksDone.Load(s); ok {
		return nil
	}
	toolMarksMu.Lock()
	defer toolMarksMu.Unlock()
	if _, ok := toolMarksDone.Load(s); ok {
		return nil
	}
	if _, err := s.control.ExecContext(ctx, schemaToolMarks); err != nil {
		return fmt.Errorf("store: apply tool marks schema: %w", err)
	}
	toolMarksDone.Store(s, struct{}{})
	return nil
}

// MarkToolsUnreliable records one "did not make real tool calls" signal for
// the exact (secretID, model) pair of userID. secretID may be "" (key unknown:
// the mark then applies to that exact model id on any key).
func (s *Store) MarkToolsUnreliable(ctx context.Context, userID, secretID, model, reason string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	model = strings.TrimSpace(model)
	if model == "" || len(model) > 256 || len(secretID) > 128 {
		return nil
	}
	if len(reason) > 64 {
		reason = reason[:64]
	}
	if err := s.toolMarksSchema(ctx); err != nil {
		return err
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO model_tool_marks(user_id, secret_id, model, reason, count, last_seen) VALUES(?,?,?,?,1,?)
		 ON CONFLICT(user_id, secret_id, model) DO UPDATE SET count = count + 1, reason = excluded.reason, last_seen = excluded.last_seen`,
		userID, secretID, model, reason, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("store: mark tools unreliable: %w", err)
	}
	return nil
}

// UnreliableToolModels returns the user's marks last seen at or after since:
// exact (secret id, model) -> count.
func (s *Store) UnreliableToolModels(ctx context.Context, userID string, since time.Time) (map[[2]string]int, error) {
	if err := s.toolMarksSchema(ctx); err != nil {
		return nil, err
	}
	rows, err := s.control.QueryContext(ctx,
		`SELECT secret_id, model, count FROM model_tool_marks WHERE user_id = ? AND last_seen >= ? LIMIT 500`,
		userID, since.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: unreliable tool models: %w", err)
	}
	defer rows.Close()
	out := map[[2]string]int{}
	for rows.Next() {
		var p [2]string
		var n int
		if err := rows.Scan(&p[0], &p[1], &n); err != nil {
			return nil, err
		}
		out[p] = n
	}
	return out, rows.Err()
}
