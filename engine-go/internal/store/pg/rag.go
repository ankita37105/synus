package pg

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

// UpsertChunk inserts or replaces a chunk (idempotent on chunkID). A nil/empty
// embedding stores NULL, i.e. the chunk is keyword-searchable only, exactly like
// the SQLite store's missing vec row. The tsvector is a generated column.
func (s *Store) UpsertChunk(ctx context.Context, userID, chunkID, threadID, body string, emb []float32) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	var vec any // nil -> NULL
	if len(emb) > 0 {
		if len(emb) != EmbeddingDim {
			return fmt.Errorf("store: embedding has %d dims, want %d", len(emb), EmbeddingDim)
		}
		lit, err := vecLiteral(emb)
		if err != nil {
			return err
		}
		vec = lit
	}
	if !s.hasVector {
		_, err := s.pool.Exec(ctx,
			`INSERT INTO memory_chunks(user_id, id, thread_id, body, created_at)
			 VALUES($1,$2,$3,$4,$5)
			 ON CONFLICT (user_id, id) DO UPDATE SET
			   thread_id = EXCLUDED.thread_id, body = EXCLUDED.body`,
			userID, chunkID, threadID, body, time.Now().UTC())
		return mapErr("upsert chunk", err)
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO memory_chunks(user_id, id, thread_id, body, embedding, created_at)
		 VALUES($1,$2,$3,$4,$5::text::halfvec,$6)
		 ON CONFLICT (user_id, id) DO UPDATE SET
		   thread_id = EXCLUDED.thread_id, body = EXCLUDED.body, embedding = EXCLUDED.embedding`,
		userID, chunkID, threadID, body, vec, time.Now().UTC())
	return mapErr("upsert chunk", err)
}

// DeleteChunk removes one chunk; absent is not an error.
func (s *Store) DeleteChunk(ctx context.Context, userID, chunkID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM memory_chunks WHERE user_id = $1 AND id = $2`, userID, chunkID)
	return mapErr("delete chunk", err)
}

// HybridSearch fuses a pgvector HNSW top-N (cosine) with a full-text top-N
// (websearch_to_tsquery, 'simple' config) using Reciprocal Rank Fusion
// (k=60) in a single SQL statement, all scoped to userID. Either half is
// skipped when its input is missing (no embedding / blank query); with neither
// it returns nil.
func (s *Store) HybridSearch(ctx context.Context, userID, query string, emb []float32, k int) ([]contracts.Chunk, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if k <= 0 {
		k = 10
	}
	sp := hybridSpec{userID: userID, text: ftsOr(query), k: k, cand: hybridCandidates}
	if k > sp.cand {
		sp.cand = k
	}
	if len(emb) > 0 {
		if len(emb) != EmbeddingDim {
			return nil, fmt.Errorf("store: query embedding has %d dims, want %d", len(emb), EmbeddingDim)
		}
		lit, err := vecLiteral(emb)
		if err != nil {
			return nil, err
		}
		if s.hasVector { // else degrade to full-text ranking
			sp.vec = lit
		}
	}
	q, args := buildHybrid(sp)
	if q == "" {
		return nil, nil
	}

	var out []contracts.Chunk
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if sp.vec != "" {
			// SET LOCAL equivalents (parameterisable, transaction-scoped).
			if _, err := tx.Exec(ctx, `SELECT set_config('hnsw.ef_search', $1, true)`, strconv.Itoa(hnswEfSearch)); err != nil {
				return err
			}
			if s.iterativeScan {
				if _, err := tx.Exec(ctx, `SELECT set_config('hnsw.iterative_scan', 'relaxed_order', true)`); err != nil {
					return err
				}
			}
		}
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c contracts.Chunk
			if err := rows.Scan(&c.ID, &c.ThreadID, &c.Body, &c.Score); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, mapErr("hybrid search", err)
	}
	return out, nil
}
