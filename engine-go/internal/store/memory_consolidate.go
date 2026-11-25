package store

// memory_consolidate.go implements contracts.MemoryConsolidator for SQLite
// (Phase 4 nightly consolidation). The decisions live in memcore
// (PlanConsolidation); this file loads the user's current memories, applies the
// plan in one transaction and offers the touch / users helpers. Twin:
// pg/memory_consolidate.go.

import (
	"context"
	"fmt"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/memcore"
)

var _ contracts.MemoryConsolidator = (*Store)(nil)

// MemoryUsers lists users that have at least one current memory.
func (s *Store) MemoryUsers(ctx context.Context) ([]string, error) {
	db, err := s.memdb(ctx)
	if err != nil {
		return nil, err
	}
	out, err := collectIDs(ctx, db, `SELECT DISTINCT user_id FROM memories WHERE valid_to IS NULL ORDER BY user_id`)
	if err != nil {
		return nil, fmt.Errorf("store: memory users: %w", err)
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// ConsolidateMemories merges near-duplicates, retires stale agent memories and
// decays unused ones for one user (see contracts.ConsolidateOpts).
func (s *Store) ConsolidateMemories(ctx context.Context, userID string, opts contracts.ConsolidateOpts) (contracts.ConsolidateReport, error) {
	var rep contracts.ConsolidateReport
	if err := validateUserID(userID); err != nil {
		return rep, err
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return rep, err
	}
	o := memcore.Defaults(opts)
	if o.Now <= 0 {
		o.Now = time.Now().UnixMilli()
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id, scope, bot_id, source, kind, embed_model, importance, tags,
		updated_at, last_used_at, last_decay_at, embedding FROM memories
		WHERE user_id = ? AND valid_to IS NULL ORDER BY updated_at DESC, rid DESC LIMIT ?`, userID, o.Limit)
	if err != nil {
		return rep, fmt.Errorf("store: consolidate scan: %w", err)
	}
	var cr []memcore.ConsRow
	for rows.Next() {
		var r memcore.ConsRow
		var scope, bot, tags string
		var emb []byte
		if err := rows.Scan(&r.ID, &scope, &bot, &r.Source, &r.Kind, &r.EmbedModel, &r.Importance, &tags,
			&r.UpdatedAt, &r.LastUsedAt, &r.LastDecayAt, &emb); err != nil {
			rows.Close()
			return rep, err
		}
		r.ScopeKey = memcore.ScopeKey(scope, bot)
		r.Tags = memcore.DecodeStrings([]byte(tags))
		r.Emb = memcore.DecodeF32(emb)
		cr = append(cr, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, err
	}

	plan := memcore.PlanConsolidation(cr, o)
	for _, m := range plan.Merges {
		if _, err := tx.ExecContext(ctx, `UPDATE memories SET valid_to = ?, superseded_by = ?, updated_at = ?
			WHERE user_id = ? AND id = ? AND valid_to IS NULL`, o.Now, m.Winner, o.Now, userID, m.Loser); err != nil {
			return rep, fmt.Errorf("store: consolidate merge: %w", err)
		}
	}
	for _, u := range plan.Updates {
		if _, err := tx.ExecContext(ctx, `UPDATE memories SET importance = ?, tags = ? WHERE user_id = ? AND id = ?`,
			u.Importance, memcore.EncodeStrings(u.Tags), userID, u.ID); err != nil {
			return rep, fmt.Errorf("store: consolidate winner: %w", err)
		}
	}
	for _, id := range plan.Retire {
		if _, err := tx.ExecContext(ctx, `UPDATE memories SET valid_to = ?, superseded_by = '' WHERE user_id = ? AND id = ? AND valid_to IS NULL`,
			o.Now, userID, id); err != nil {
			return rep, fmt.Errorf("store: consolidate retire: %w", err)
		}
	}
	for _, d := range plan.Decay {
		if _, err := tx.ExecContext(ctx, `UPDATE memories SET importance = ?, last_decay_at = ? WHERE user_id = ? AND id = ?`,
			d.Importance, o.Now, userID, d.ID); err != nil {
			return rep, fmt.Errorf("store: consolidate decay: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return rep, err
	}
	return contracts.ConsolidateReport{Merged: len(plan.Merges), Retired: len(plan.Retire), Decayed: len(plan.Decay)}, nil
}

// TouchMemories sets last_used_at on the user's memories.
func (s *Store) TouchMemories(ctx context.Context, userID string, ids []string, at int64) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	if at <= 0 {
		at = time.Now().UnixMilli()
	}
	for len(ids) > 0 {
		n := min(len(ids), 400)
		args := []any{at, userID}
		for _, id := range ids[:n] {
			args = append(args, id)
		}
		if _, err := db.ExecContext(ctx, `UPDATE memories SET last_used_at = ? WHERE user_id = ? AND id IN (`+placeholders(n)+`)`, args...); err != nil {
			return fmt.Errorf("store: touch memories: %w", err)
		}
		ids = ids[n:]
	}
	return nil
}
