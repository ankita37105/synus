package pg

// memory_consolidate.go implements contracts.MemoryConsolidator for Postgres
// (Phase 4 nightly consolidation). Twin of store/memory_consolidate.go: the
// decisions are memcore.PlanConsolidation, shared with SQLite. The near-dup scan
// computes cosine in Go over the user's current rows (at most opts.Limit), so it
// works for halfvec (read back as text) and bytea embeddings alike.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/memcore"
)

var _ contracts.MemoryConsolidator = (*Store)(nil)

// MemoryUsers lists users that have at least one current memory.
func (s *Store) MemoryUsers(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT user_id FROM memories WHERE valid_to IS NULL ORDER BY user_id`)
	if err != nil {
		return nil, mapErr("memory users", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, mapErr("memory users", err)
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
	hv, err := s.memHalfvec(ctx)
	if err != nil {
		return rep, err
	}
	o := memcore.Defaults(opts)
	if o.Now <= 0 {
		o.Now = time.Now().UnixMilli()
	}
	embCol := "m.embedding"
	if hv {
		embCol = "m.embedding::text"
	}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		// FOR UPDATE keeps a concurrent AddMemory bump or a second consolidation
		// from interleaving with the plan.
		rows, err := tx.Query(ctx, `SELECT m.id, m.scope, m.bot_id, m.source, m.kind, m.embed_model, m.importance, m.tags,
			m.updated_at, m.last_used_at, m.last_decay_at, `+embCol+` FROM memories m
			WHERE m.user_id = $1 AND m.valid_to IS NULL ORDER BY m.updated_at DESC, m.id DESC LIMIT $2 FOR UPDATE OF m`,
			userID, o.Limit)
		if err != nil {
			return err
		}
		var cr []memcore.ConsRow
		for rows.Next() {
			var r memcore.ConsRow
			var scope, bot string
			var imp int16
			var tags []byte
			if hv {
				var t *string
				if err := rows.Scan(&r.ID, &scope, &bot, &r.Source, &r.Kind, &r.EmbedModel, &imp, &tags,
					&r.UpdatedAt, &r.LastUsedAt, &r.LastDecayAt, &t); err != nil {
					rows.Close()
					return err
				}
				if t != nil {
					r.Emb = memcore.ParseVecText(*t)
				}
			} else {
				var b []byte
				if err := rows.Scan(&r.ID, &scope, &bot, &r.Source, &r.Kind, &r.EmbedModel, &imp, &tags,
					&r.UpdatedAt, &r.LastUsedAt, &r.LastDecayAt, &b); err != nil {
					rows.Close()
					return err
				}
				r.Emb = memcore.DecodeF32(b)
			}
			r.Importance = int(imp)
			r.ScopeKey = memcore.ScopeKey(scope, bot)
			r.Tags = memcore.DecodeStrings(tags)
			cr = append(cr, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		plan := memcore.PlanConsolidation(cr, o)
		for _, m := range plan.Merges {
			if _, err := tx.Exec(ctx, `UPDATE memories SET valid_to = $1, superseded_by = $2, updated_at = $1
				WHERE user_id = $3 AND id = $4 AND valid_to IS NULL`, o.Now, m.Winner, userID, m.Loser); err != nil {
				return fmt.Errorf("merge: %w", err)
			}
		}
		for _, u := range plan.Updates {
			if _, err := tx.Exec(ctx, `UPDATE memories SET importance = $1, tags = $2::jsonb WHERE user_id = $3 AND id = $4`,
				u.Importance, memcore.EncodeStrings(u.Tags), userID, u.ID); err != nil {
				return fmt.Errorf("winner: %w", err)
			}
		}
		for _, id := range plan.Retire {
			if _, err := tx.Exec(ctx, `UPDATE memories SET valid_to = $1, superseded_by = '' WHERE user_id = $2 AND id = $3 AND valid_to IS NULL`,
				o.Now, userID, id); err != nil {
				return fmt.Errorf("retire: %w", err)
			}
		}
		for _, d := range plan.Decay {
			if _, err := tx.Exec(ctx, `UPDATE memories SET importance = $1, last_decay_at = $2 WHERE user_id = $3 AND id = $4`,
				d.Importance, o.Now, userID, d.ID); err != nil {
				return fmt.Errorf("decay: %w", err)
			}
		}
		rep = contracts.ConsolidateReport{Merged: len(plan.Merges), Retired: len(plan.Retire), Decayed: len(plan.Decay)}
		return nil
	})
	if err != nil {
		return contracts.ConsolidateReport{}, mapErr("consolidate memories", err)
	}
	return rep, nil
}

// TouchMemories sets last_used_at on the user's memories.
func (s *Store) TouchMemories(ctx context.Context, userID string, ids []string, at int64) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	if at <= 0 {
		at = time.Now().UnixMilli()
	}
	_, err := s.pool.Exec(ctx, `UPDATE memories SET last_used_at = $1 WHERE user_id = $2 AND id = ANY($3::text[])`, at, userID, ids)
	return mapErr("touch memories", err)
}
