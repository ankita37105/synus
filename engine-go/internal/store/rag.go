package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// rrfK is the Reciprocal Rank Fusion damping constant. 60 is the value from the
// original RRF paper and works well for merging two short result lists.
const rrfK = 60.0

// UpsertChunk writes a chunk's text to chunks + fts_chunks and, when sqlite-vec
// is available, its embedding to vec_chunks. The three tables are tied together
// by the chunks table's implicit integer rowid so KNN/BM25 hits map back to the
// same chunk. It is idempotent on chunkID.
func (s *Store) UpsertChunk(ctx context.Context, userID, chunkID, threadID, body string, emb []float32) error {
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Resolve (or create) the stable rowid for this chunk id.
	var rowid int64
	err = tx.QueryRowContext(ctx, `SELECT rowid FROM chunks WHERE id = ?`, chunkID).Scan(&rowid)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		res, ierr := tx.ExecContext(ctx,
			`INSERT INTO chunks(id, thread_id, body, created_at) VALUES(?,?,?,?)`,
			chunkID, threadID, body, time.Now().UTC().Unix(),
		)
		if ierr != nil {
			return fmt.Errorf("store: insert chunk: %w", ierr)
		}
		if rowid, ierr = res.LastInsertId(); ierr != nil {
			return ierr
		}
	case err != nil:
		return fmt.Errorf("store: lookup chunk: %w", err)
	default:
		if _, uerr := tx.ExecContext(ctx,
			`UPDATE chunks SET thread_id = ?, body = ? WHERE rowid = ?`,
			threadID, body, rowid,
		); uerr != nil {
			return fmt.Errorf("store: update chunk: %w", uerr)
		}
		// Clear old index rows so we can re-insert fresh ones.
		if _, derr := tx.ExecContext(ctx, `DELETE FROM fts_chunks WHERE rowid = ?`, rowid); derr != nil {
			return fmt.Errorf("store: clear fts row: %w", derr)
		}
		if v.vec {
			if _, derr := tx.ExecContext(ctx, `DELETE FROM vec_chunks WHERE rowid = ?`, rowid); derr != nil {
				return fmt.Errorf("store: clear vec row: %w", derr)
			}
		}
	}

	// Keyword half (always present).
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO fts_chunks(rowid, chunk_id, body) VALUES(?,?,?)`,
		rowid, chunkID, body,
	); err != nil {
		return fmt.Errorf("store: index fts: %w", err)
	}

	// Vector half (only when sqlite-vec loaded and an embedding was supplied).
	if v.vec && len(emb) > 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO vec_chunks(rowid, embedding) VALUES(?,?)`,
			rowid, encodeVec(emb),
		); err != nil {
			return fmt.Errorf("store: index vec: %w", err)
		}
	}

	return tx.Commit()
}

// DeleteChunk removes one chunk and its index rows; absent is not an error.
func (s *Store) DeleteChunk(ctx context.Context, userID, chunkID string) error {
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rowid int64
	err = tx.QueryRowContext(ctx, `SELECT rowid FROM chunks WHERE id = ?`, chunkID).Scan(&rowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: lookup chunk: %w", err)
	}
	stmts := []string{`DELETE FROM fts_chunks WHERE rowid = ?`}
	if v.vec {
		stmts = append(stmts, `DELETE FROM vec_chunks WHERE rowid = ?`)
	}
	stmts = append(stmts, `DELETE FROM chunks WHERE rowid = ?`)
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q, rowid); err != nil {
			return fmt.Errorf("store: delete chunk: %w", err)
		}
	}
	return tx.Commit()
}

// HybridSearch runs a sqlite-vec KNN and an FTS5 BM25 query, merges the two
// ranked lists with Reciprocal Rank Fusion, and returns the top-k chunks. If the
// vector half is unavailable (extension not loaded or no query embedding) it
// returns the keyword results alone.
func (s *Store) HybridSearch(ctx context.Context, userID, query string, emb []float32, k int) ([]contracts.Chunk, error) {
	if k <= 0 {
		k = 10
	}
	v, err := s.vault(userID)
	if err != nil {
		return nil, err
	}

	// Fuse ranked rowid lists: score(rowid) += 1 / (rrfK + position).
	fused := make(map[int64]float64)
	addRanked := func(ids []int64) {
		for pos, id := range ids {
			fused[id] += 1.0 / (rrfK + float64(pos))
		}
	}

	// Vector half — guarded: a runtime failure (e.g. extension missing on this
	// connection) degrades to keyword-only rather than erroring the request.
	if v.vec && len(emb) > 0 {
		// A runtime KNN failure is non-fatal: skip the vector half and let the
		// keyword half answer the query.
		if ids, verr := vecKNN(ctx, v.ro, emb, k); verr == nil {
			addRanked(ids)
		}
	}

	// Keyword half.
	if match := buildFTSMatch(query); match != "" {
		ids, ferr := ftsBM25(ctx, v.ro, match, k)
		if ferr != nil {
			return nil, ferr
		}
		addRanked(ids)
	}

	if len(fused) == 0 {
		return nil, nil
	}

	// Rank fused rowids by descending score.
	type scored struct {
		rowid int64
		score float64
	}
	ranked := make([]scored, 0, len(fused))
	for id, sc := range fused {
		ranked = append(ranked, scored{id, sc})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].rowid < ranked[j].rowid
	})
	if len(ranked) > k {
		ranked = ranked[:k]
	}

	// Hydrate the winning chunks, preserving fused order and carrying the score.
	out := make([]contracts.Chunk, 0, len(ranked))
	for _, r := range ranked {
		var c contracts.Chunk
		err := v.ro.QueryRowContext(ctx,
			`SELECT id, thread_id, body FROM chunks WHERE rowid = ?`, r.rowid,
		).Scan(&c.ID, &c.ThreadID, &c.Body)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		c.Score = r.score
		out = append(out, c)
	}
	return out, nil
}

// vecKNN returns rowids of the k nearest vectors, closest first.
func vecKNN(ctx context.Context, db *sql.DB, emb []float32, k int) ([]int64, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT rowid FROM vec_chunks
		 WHERE embedding MATCH ?
		 ORDER BY distance
		 LIMIT ?`,
		encodeVec(emb), k,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRowids(rows)
}

// ftsBM25 returns rowids ranked by BM25 relevance, best first.
func ftsBM25(ctx context.Context, db *sql.DB, match string, k int) ([]int64, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT rowid FROM fts_chunks
		 WHERE fts_chunks MATCH ?
		 ORDER BY bm25(fts_chunks)
		 LIMIT ?`,
		match, k,
	)
	if err != nil {
		return nil, fmt.Errorf("store: fts search: %w", err)
	}
	defer rows.Close()
	return scanRowids(rows)
}

func scanRowids(rows *sql.Rows) ([]int64, error) {
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// buildFTSMatch turns an arbitrary user query into a safe FTS5 MATCH expression:
// each alphanumeric token is quoted as a phrase and the tokens are OR-ed, so
// punctuation or FTS operators in the query can never produce a syntax error.
func buildFTSMatch(query string) string {
	fields := strings.FieldsFunc(query, func(r rune) bool {
		return !(r == '_' ||
			(r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9'))
	})
	terms := make([]string, 0, min(len(fields), maxFTSTerms))
	seen := map[string]bool{}
	for _, f := range fields {
		if f == "" {
			continue
		}
		if len(f) > maxFTSTermBytes {
			f = f[:maxFTSTermBytes]
		}
		lf := strings.ToLower(f)
		if seen[lf] {
			continue
		}
		seen[lf] = true
		terms = append(terms, `"`+f+`"`)
		if len(terms) == maxFTSTerms {
			break // an OR of hundreds of terms is a cheap way to burn CPU
		}
	}
	return strings.Join(terms, " OR ")
}

// buildFTSMatch caps: distinct terms per query and bytes per term.
const (
	maxFTSTerms     = 32
	maxFTSTermBytes = 64
)
