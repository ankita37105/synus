package store

// pools.go implements contracts.PoolStore on the SQLite control.db. Its tables
// are created lazily (pattern: admin.go) so schema_control.sql stays untouched.
// The Postgres version is store/pg/pools.go (migration 012).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.PoolStore = (*Store)(nil)

const schemaPools = `
CREATE TABLE IF NOT EXISTS model_pools(
  id            TEXT PRIMARY KEY,
  user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  alias         TEXT NOT NULL,
  strategy      TEXT NOT NULL DEFAULT 'priority',
  allowed_fails INTEGER NOT NULL DEFAULT 3,
  cooldown_s    INTEGER NOT NULL DEFAULT 60,
  retry_budget  INTEGER NOT NULL DEFAULT 2,
  created_at    INTEGER NOT NULL,
  UNIQUE(user_id, alias)
);
CREATE TABLE IF NOT EXISTS model_pool_members(
  pool_id   TEXT NOT NULL REFERENCES model_pools(id) ON DELETE CASCADE,
  secret_id TEXT NOT NULL REFERENCES secrets(id) ON DELETE CASCADE,
  model     TEXT NOT NULL,
  weight    INTEGER NOT NULL DEFAULT 1,
  priority  INTEGER NOT NULL DEFAULT 0,
  enabled   INTEGER NOT NULL DEFAULT 1,
  rpm_limit INTEGER,
  tpm_limit INTEGER,
  ord       INTEGER NOT NULL,
  PRIMARY KEY(pool_id, ord)
);
CREATE INDEX IF NOT EXISTS idx_pool_members_secret ON model_pool_members(secret_id);
`

var (
	poolSchemaDone sync.Map // *Store -> struct{}
	poolSchemaMu   sync.Mutex
)

func (s *Store) pdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := poolSchemaDone.Load(s); ok {
		return s.control, nil
	}
	poolSchemaMu.Lock()
	defer poolSchemaMu.Unlock()
	if _, ok := poolSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaPools); err != nil {
		return nil, fmt.Errorf("store: apply pools schema: %w", err)
	}
	poolSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

type rowQueryer interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

func scanPoolRow(row interface{ Scan(...any) error }) (contracts.Pool, error) {
	var p contracts.Pool
	var created int64
	err := row.Scan(&p.ID, &p.UserID, &p.Alias, &p.Strategy, &p.AllowedFails, &p.CooldownS, &p.RetryBudget, &created)
	p.CreatedAt = time.Unix(created, 0).UTC()
	return p, err
}

const poolCols = `id, user_id, alias, strategy, allowed_fails, cooldown_s, retry_budget, created_at`

// loadMembers fills Members. The join on secrets hides members whose secret is
// gone even if a cascade did not run.
func loadMembers(ctx context.Context, q rowQueryer, pools []contracts.Pool) error {
	for i := range pools {
		rows, err := q.QueryContext(ctx,
			`SELECT m.secret_id, m.model, m.weight, m.priority, m.enabled, m.rpm_limit, m.tpm_limit
			   FROM model_pool_members m JOIN secrets s ON s.id = m.secret_id
			  WHERE m.pool_id = ? ORDER BY m.ord`, pools[i].ID)
		if err != nil {
			return err
		}
		pools[i].Members = []contracts.PoolMember{}
		for rows.Next() {
			var m contracts.PoolMember
			var en int
			var rpm, tpm sql.NullInt64
			if err := rows.Scan(&m.SecretID, &m.Model, &m.Weight, &m.Priority, &en, &rpm, &tpm); err != nil {
				rows.Close()
				return err
			}
			m.Enabled = en != 0
			if rpm.Valid {
				v := int(rpm.Int64)
				m.RPMLimit = &v
			}
			if tpm.Valid {
				v := int(tpm.Int64)
				m.TPMLimit = &v
			}
			pools[i].Members = append(pools[i].Members, m)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	return nil
}

func nullInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func insertMembers(ctx context.Context, tx *sql.Tx, poolID string, ms []contracts.PoolMember) error {
	for i, m := range ms {
		en := 0
		if m.Enabled {
			en = 1
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO model_pool_members(pool_id, secret_id, model, weight, priority, enabled, rpm_limit, tpm_limit, ord)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			poolID, m.SecretID, m.Model, m.Weight, m.Priority, en, nullInt(m.RPMLimit), nullInt(m.TPMLimit), i); err != nil {
			return err
		}
	}
	return nil
}

// CreatePool implements contracts.PoolStore.
func (s *Store) CreatePool(ctx context.Context, p contracts.Pool) (contracts.Pool, error) {
	if err := validateUserID(p.UserID); err != nil {
		return contracts.Pool{}, err
	}
	db, err := s.pdb(ctx)
	if err != nil {
		return contracts.Pool{}, err
	}
	p.Normalize()
	if p.ID == "" {
		p.ID = newID()
	}
	p.CreatedAt = time.Now().UTC().Truncate(time.Second)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Pool{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO model_pools(`+poolCols+`) VALUES(?,?,?,?,?,?,?,?)`,
		p.ID, p.UserID, p.Alias, p.Strategy, p.AllowedFails, p.CooldownS, p.RetryBudget, p.CreatedAt.Unix()); err != nil {
		if isUniqueErr(err) {
			return contracts.Pool{}, fmt.Errorf("%w: pool alias %q taken", ErrConflict, p.Alias)
		}
		return contracts.Pool{}, err
	}
	if err := insertMembers(ctx, tx, p.ID, p.Members); err != nil {
		return contracts.Pool{}, err
	}
	if err := tx.Commit(); err != nil {
		return contracts.Pool{}, err
	}
	return s.GetPool(ctx, p.UserID, p.ID)
}

func (s *Store) onePool(ctx context.Context, where string, args ...any) (contracts.Pool, error) {
	db, err := s.pdb(ctx)
	if err != nil {
		return contracts.Pool{}, err
	}
	p, err := scanPoolRow(db.QueryRowContext(ctx, `SELECT `+poolCols+` FROM model_pools WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Pool{}, ErrNotFound
	}
	if err != nil {
		return contracts.Pool{}, err
	}
	ps := []contracts.Pool{p}
	if err := loadMembers(ctx, db, ps); err != nil {
		return contracts.Pool{}, err
	}
	return ps[0], nil
}

// GetPool implements contracts.PoolStore.
func (s *Store) GetPool(ctx context.Context, userID, id string) (contracts.Pool, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Pool{}, err
	}
	return s.onePool(ctx, `user_id = ? AND id = ?`, userID, id)
}

// GetPoolByAlias implements contracts.PoolStore.
func (s *Store) GetPoolByAlias(ctx context.Context, userID, alias string) (contracts.Pool, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Pool{}, err
	}
	return s.onePool(ctx, `user_id = ? AND alias = ?`, userID, alias)
}

// ListPools implements contracts.PoolStore.
func (s *Store) ListPools(ctx context.Context, userID string) ([]contracts.Pool, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.pdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+poolCols+` FROM model_pools WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	out := []contracts.Pool{}
	for rows.Next() {
		p, err := scanPoolRow(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err := loadMembers(ctx, db, out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdatePool implements contracts.PoolStore.
func (s *Store) UpdatePool(ctx context.Context, p contracts.Pool) (contracts.Pool, error) {
	if err := validateUserID(p.UserID); err != nil {
		return contracts.Pool{}, err
	}
	db, err := s.pdb(ctx)
	if err != nil {
		return contracts.Pool{}, err
	}
	p.Normalize()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Pool{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE model_pools SET alias=?, strategy=?, allowed_fails=?, cooldown_s=?, retry_budget=? WHERE id=? AND user_id=?`,
		p.Alias, p.Strategy, p.AllowedFails, p.CooldownS, p.RetryBudget, p.ID, p.UserID)
	if err != nil {
		if isUniqueErr(err) {
			return contracts.Pool{}, fmt.Errorf("%w: pool alias %q taken", ErrConflict, p.Alias)
		}
		return contracts.Pool{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Pool{}, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM model_pool_members WHERE pool_id = ?`, p.ID); err != nil {
		return contracts.Pool{}, err
	}
	if err := insertMembers(ctx, tx, p.ID, p.Members); err != nil {
		return contracts.Pool{}, err
	}
	if err := tx.Commit(); err != nil {
		return contracts.Pool{}, err
	}
	return s.GetPool(ctx, p.UserID, p.ID)
}

// DeletePool implements contracts.PoolStore.
func (s *Store) DeletePool(ctx context.Context, userID, id string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.pdb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM model_pools WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
