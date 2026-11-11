package pg

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// MigrateRiver applies River's own schema migrations (river_job, river_queue,
// river_leader, ...) to the same database. River versions its tables itself, so
// they are NOT part of the goose migrations. It is idempotent and safe to call
// on every start (or run `river migrate-up --database-url "$DATABASE_URL"`).
func MigrateRiver(ctx context.Context, pool *pgxpool.Pool) error {
	m, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return fmt.Errorf("pg: river migrator: %w", err)
	}
	if _, err := m.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("pg: river migrate: %w", err)
	}
	return nil
}
