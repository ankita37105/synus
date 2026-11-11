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
	return true, versionAtLeast(ver, 0, 8)
}
