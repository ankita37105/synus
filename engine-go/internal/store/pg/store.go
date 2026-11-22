package pg

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/synus/hub/internal/contracts"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Store is the Postgres contracts.Store.
type Store struct {
	pool *pgxpool.Pool
	// hasVector is true when pgvector is usable and memory_chunks.embedding exists.
	hasVector bool
	// iterativeScan is true when the installed pgvector (>= 0.8) supports
	// hnsw.iterative_scan, needed for tenant-filtered HNSW queries.
	iterativeScan bool
}

var _ contracts.Store = (*Store)(nil)

// Option customises Open.
type Option func(*options)

type options struct {
	maxConns int32
	river    bool
}

// WithMaxConns caps the pool size (default: pgx default, max(4, NumCPU)); it
// overrides any pool_max_conns in the URL. The hub passes SYNUS_PG_MAX_CONNS (32).
func WithMaxConns(n int32) Option { return func(o *options) { o.maxConns = n } }

// WithRiverMigrations also applies the River job-queue migrations on Open.
func WithRiverMigrations() Option { return func(o *options) { o.river = true } }

// Open connects to databaseURL, applies the embedded goose migrations (guarded
// by a Postgres advisory session lock so concurrent hub replicas are safe) and
// returns the store. pgvector is optional: when it is available (and the role may
// create it) the embedding column and HNSW index are added, else memory is
// full-text only. See README.md.
func Open(ctx context.Context, databaseURL string, opts ...Option) (*Store, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("pg: parse database url: %w", err)
	}
	if o.maxConns > 0 {
		cfg.MaxConns = o.maxConns
	}
	if cfg.MaxConns < 2 {
		cfg.MaxConns = 2 // migrations hold a locker connection plus a worker connection
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("pg: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pg: ping: %w", err)
	}
	if err := migrateUp(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	if o.river {
		if err := MigrateRiver(ctx, pool); err != nil {
			pool.Close()
			return nil, err
		}
	}
	s := &Store{pool: pool}
	s.hasVector, s.iterativeScan = ensureVector(ctx, pool)
	return s, nil
}

// migrateUp applies every pending embedded migration.
func migrateUp(ctx context.Context, pool *pgxpool.Pool) error {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("pg: migration locker: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub, goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("pg: migration provider: %w", err)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("pg: migrate: %w", err)
	}
	return nil
}

// Close releases the connection pool.
func (s *Store) Close() error {
	s.pool.Close()
	return nil
}

// Pool exposes the pool so the hub can share it with River.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// dbtx is satisfied by *pgxpool.Pool and pgx.Tx.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// inTx runs fn in a transaction (commit on nil, rollback otherwise).
func (s *Store) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, fn)
}
