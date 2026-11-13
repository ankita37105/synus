// Package pvsql implements contracts.PVaultStore and contracts.AccountSecStore
// once, over database/sql, for both engines: SQLite (control.db, unix-integer
// timestamps) and Postgres (pgx stdlib, timestamptz). The two stores differ only
// in how timestamps are written and read and in placeholder syntax, which the
// query rewriter below hides. Every table is the one frozen in
// docs/specs/PVAULT-API.md sections 10 to 12.
//
// Nothing in here ever sees plaintext: items are ciphertext blobs, secrets are
// hashed or sealed by the caller.
package pvsql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/synus/hub/internal/contracts"
)

// X is the shared implementation. Construct with New.
type X struct {
	db *sql.DB
	pg bool
}

var (
	_ contracts.PVaultStore     = (*X)(nil)
	_ contracts.AccountSecStore = (*X)(nil)
)

// New wraps db. postgres selects the Postgres dialect.
func New(db *sql.DB, postgres bool) *X { return &X{db: db, pg: postgres} }

// runner is satisfied by *sql.DB and *sql.Tx.
type runner interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

var (
	reUnix  = regexp.MustCompile(`UNIX\(([\w.]+)\)`)
	reUnset = regexp.MustCompile(`UNSET\(([\w.]+)\)`)
	reIsSet = regexp.MustCompile(`ISSET\(([\w.]+)\)`)
)

// q rewrites a dialect-neutral query:
//
//	UNIX(col)  -> the column as unix seconds (0 when NULL)
//	UNSET(col) -> predicate "column is unset" (0 on SQLite, NULL on Postgres)
//	ISSET(col) -> its negation
//	@?         -> a timestamp parameter (unix seconds in the Go argument)
//	?          -> placeholder ($n on Postgres)
func (x *X) q(query string) string {
	if !x.pg {
		query = reUnix.ReplaceAllString(query, "$1")
		query = reUnset.ReplaceAllString(query, "$1 = 0")
		query = reIsSet.ReplaceAllString(query, "$1 <> 0")
		return strings.ReplaceAll(query, "@?", "?")
	}
	query = reUnix.ReplaceAllString(query, "COALESCE(EXTRACT(EPOCH FROM $1)::bigint,0)")
	query = reUnset.ReplaceAllString(query, "$1 IS NULL")
	query = reIsSet.ReplaceAllString(query, "$1 IS NOT NULL")
	query = strings.ReplaceAll(query, "@?", "to_timestamp(CAST(? AS bigint))")
	var b strings.Builder
	n := 0
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

func (x *X) exec(ctx context.Context, r runner, query string, args ...any) (int64, error) {
	res, err := r.ExecContext(ctx, x.q(query), args...)
	if err != nil {
		return 0, mapErr(err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (x *X) row(ctx context.Context, r runner, query string, args ...any) *sql.Row {
	return r.QueryRowContext(ctx, x.q(query), args...)
}

func (x *X) rows(ctx context.Context, r runner, query string, args ...any) (*sql.Rows, error) {
	rs, err := r.QueryContext(ctx, x.q(query), args...)
	return rs, mapErr(err)
}

// tx runs fn in a transaction.
func (x *X) tx(ctx context.Context, fn func(t *sql.Tx) error) error {
	t, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	if err := fn(t); err != nil {
		return err
	}
	return t.Commit()
}

// mapErr converts engine errors to the contract sentinels.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "23505":
			return fmt.Errorf("%w: %v", contracts.ErrConflict, err)
		case "23503":
			return fmt.Errorf("%w: %v", contracts.ErrNotFound, err)
		}
		return err
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "UNIQUE constraint failed"), strings.Contains(msg, "PRIMARY KEY"):
		return fmt.Errorf("%w: %v", contracts.ErrConflict, err)
	case strings.Contains(msg, "FOREIGN KEY constraint failed"):
		return fmt.Errorf("%w: %v", contracts.ErrNotFound, err)
	}
	return err
}

// notFoundIfZero maps a zero-row update to ErrNotFound.
func notFoundIfZero(n int64, err error) error {
	if err != nil {
		return err
	}
	if n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// ---- helpers shared by both halves ----

func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}
