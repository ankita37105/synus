package pg

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

// vectorAdvisoryKey serialises ensureVector across hub replicas.
const vectorAdvisoryKey int64 = 0x53796e7573766563 // "Synusvec"

// ensureVector idempotently enables semantic search: if pgvector (>= 0.7, for
// halfvec) is available and creatable it adds memory_chunks.embedding and the
// HNSW index. It never fails Open: on any problem it logs once and returns
// hasVector=false so memory works full-text only. A later Open retries.
func ensureVector(ctx context.Context, pool *pgxpool.Pool) (hasVector, iterativeScan bool) {
	log := slog.Default()
	disabled := func(why string, args ...any) (bool, bool) {
		log.Warn("pgvector not available — semantic search disabled, full-text only", append([]any{"reason", why}, args...)...)
		return false, false
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return disabled("acquire connection", "err", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, vectorAdvisoryKey); err != nil {
		return disabled("advisory lock", "err", err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, vectorAdvisoryKey)
	}()

	var ver string
	_ = conn.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = 'vector'`).Scan(&ver)
	if ver == "" {
		var avail int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_available_extensions WHERE name = 'vector'`).Scan(&avail); err != nil || avail == 0 {
			return disabled("extension not installed on server")
		}
		if _, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector`); err != nil {
			return disabled("CREATE EXTENSION vector failed (needs privileges; create it once as superuser)", "err", err)
		}
		if err := conn.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = 'vector'`).Scan(&ver); err != nil {
			return disabled("extension missing after create", "err", err)
		}
	}
	if !versionAtLeast(ver, 0, 7) {
		return disabled("pgvector too old, need >= 0.7 for halfvec", "version", ver)
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE memory_chunks ADD COLUMN IF NOT EXISTS embedding halfvec(384)`); err != nil {
		return disabled("add embedding column", "err", err)
	}
	if _, err := conn.Exec(ctx, `CREATE INDEX IF NOT EXISTS memory_chunks_embedding_hnsw_idx ON memory_chunks
  USING hnsw (embedding halfvec_cosine_ops) WITH (m = 16, ef_construction = 64)`); err != nil {
		return disabled("create hnsw index", "err", err)
	}
	convertMemoriesToHalfvec(ctx, conn, log)
	return true, versionAtLeast(ver, 0, 8)
}

// convertMemoriesToHalfvec upgrades memories.embedding from bytea to
// halfvec(384) when the hub was first installed without pgvector (migration
// 024 falls back to bytea) and pgvector is available now. The old float32
// blobs are dropped and every row is queued for re-embedding (embed_model reset
// and emb_skip = false put it back in MemoriesMissingEmbedding, which the
// memory service sweep drains). Idempotent and best effort: the caller holds
// the vector advisory lock; any failure rolls back and keeps the bytea column.
// It runs inside Open, before any Store (and its memVecMode cache) exists.
func convertMemoriesToHalfvec(ctx context.Context, conn *pgxpool.Conn, log *slog.Logger) {
	var typ string
	err := conn.QueryRow(ctx, `SELECT format_type(atttypid, atttypmod) FROM pg_attribute
		WHERE attrelid = to_regclass('memories') AND attname = 'embedding' AND NOT attisdropped`).Scan(&typ)
	if err != nil || typ != "bytea" {
		return // no memories table / already halfvec / unexpected type
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		log.Warn("memories embedding upgrade: begin failed", "err", err)
		return
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	for _, q := range []string{
		`ALTER TABLE memories DROP COLUMN embedding`,
		`ALTER TABLE memories ADD COLUMN embedding halfvec(384)`,
		`CREATE INDEX IF NOT EXISTS memories_embedding_hnsw_idx ON memories
  USING hnsw (embedding halfvec_cosine_ops) WITH (m = 16, ef_construction = 64)`,
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			log.Warn("memories embedding upgrade failed, keeping bytea", "err", err)
			return
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE memories SET embed_model = '', emb_skip = false`)
	if err != nil {
		log.Warn("memories embedding upgrade failed, keeping bytea", "err", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		log.Warn("memories embedding upgrade: commit failed, keeping bytea", "err", err)
		return
	}
	log.Info("memories.embedding upgraded from bytea to halfvec(384); rows queued for re-embedding", "rows", tag.RowsAffected())
}
