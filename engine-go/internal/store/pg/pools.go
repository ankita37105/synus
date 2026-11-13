package pg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/synus/hub/internal/contracts"
)

var _ contracts.PoolStore = (*Store)(nil)

const poolCols = `id, user_id, alias, strategy, allowed_fails, cooldown_s, retry_budget, created_at`

type poolQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func scanPool(row pgx.Row) (contracts.Pool, error) {
	var p contracts.Pool
	var created time.Time
	err := row.Scan(&p.ID, &p.UserID, &p.Alias, &p.Strategy, &p.AllowedFails, &p.CooldownS, &p.RetryBudget, &created)
	p.CreatedAt = created.UTC()
	return p, err
}

// loadPoolMembers fills Members (the join hides members of a deleted secret).
func loadPoolMembers(ctx context.Context, q poolQuerier, pools []contracts.Pool) error {
	for i := range pools {
		rows, err := q.Query(ctx,
			`SELECT m.secret_id, m.model, m.weight, m.priority, m.enabled, m.rpm_limit, m.tpm_limit
			   FROM model_pool_members m JOIN secrets s ON s.id = m.secret_id
			  WHERE m.pool_id = $1 ORDER BY m.ord`, pools[i].ID)
		if err != nil {
			return err
		}
		pools[i].Members = []contracts.PoolMember{}
		for rows.Next() {
			var m contracts.PoolMember
			if err := rows.Scan(&m.SecretID, &m.Model, &m.Weight, &m.Priority, &m.Enabled, &m.RPMLimit, &m.TPMLimit); err != nil {
				rows.Close()
				return err
			}
			pools[i].Members = append(pools[i].Members, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

func insertPoolMembers(ctx context.Context, tx pgx.Tx, poolID string, ms []contracts.PoolMember) error {
	for i, m := range ms {
		if _, err := tx.Exec(ctx,
			`INSERT INTO model_pool_members(pool_id, secret_id, model, weight, priority, enabled, rpm_limit, tpm_limit, ord)
			 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			poolID, m.SecretID, m.Model, m.Weight, m.Priority, m.Enabled, m.RPMLimit, m.TPMLimit, i); err != nil {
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
	p.Normalize()
	if p.ID == "" {
		p.ID = newID()
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO model_pools(`+poolCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,now())`,
			p.ID, p.UserID, p.Alias, p.Strategy, p.AllowedFails, p.CooldownS, p.RetryBudget); err != nil {
			return err
		}
		return insertPoolMembers(ctx, tx, p.ID, p.Members)
	})
	if err != nil {
		return contracts.Pool{}, mapErr("create pool", err)
	}
	return s.GetPool(ctx, p.UserID, p.ID)
}

func (s *Store) onePool(ctx context.Context, op, where string, args ...any) (contracts.Pool, error) {
	p, err := scanPool(s.pool.QueryRow(ctx, `SELECT `+poolCols+` FROM model_pools WHERE `+where, args...))
	if err != nil {
		return contracts.Pool{}, mapErr(op, err)
	}
	ps := []contracts.Pool{p}
	if err := loadPoolMembers(ctx, s.pool, ps); err != nil {
		return contracts.Pool{}, mapErr(op, err)
	}
	return ps[0], nil
}

// GetPool implements contracts.PoolStore.
func (s *Store) GetPool(ctx context.Context, userID, id string) (contracts.Pool, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Pool{}, err
	}
	return s.onePool(ctx, "get pool", `user_id = $1 AND id = $2`, userID, id)
}

// GetPoolByAlias implements contracts.PoolStore.
func (s *Store) GetPoolByAlias(ctx context.Context, userID, alias string) (contracts.Pool, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Pool{}, err
	}
	return s.onePool(ctx, "get pool", `user_id = $1 AND alias = $2`, userID, alias)
}

// ListPools implements contracts.PoolStore.
func (s *Store) ListPools(ctx context.Context, userID string) ([]contracts.Pool, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+poolCols+` FROM model_pools WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, mapErr("list pools", err)
	}
	out := []contracts.Pool{}
	for rows.Next() {
		p, err := scanPool(rows)
		if err != nil {
			rows.Close()
			return nil, mapErr("list pools", err)
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, mapErr("list pools", err)
	}
	if err := loadPoolMembers(ctx, s.pool, out); err != nil {
		return nil, mapErr("list pools", err)
	}
	return out, nil
}

// UpdatePool implements contracts.PoolStore.
func (s *Store) UpdatePool(ctx context.Context, p contracts.Pool) (contracts.Pool, error) {
	if err := validateUserID(p.UserID); err != nil {
		return contracts.Pool{}, err
	}
	p.Normalize()
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE model_pools SET alias=$3, strategy=$4, allowed_fails=$5, cooldown_s=$6, retry_budget=$7
			  WHERE id=$1 AND user_id=$2`,
			p.ID, p.UserID, p.Alias, p.Strategy, p.AllowedFails, p.CooldownS, p.RetryBudget)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return contracts.ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM model_pool_members WHERE pool_id = $1`, p.ID); err != nil {
			return err
		}
		return insertPoolMembers(ctx, tx, p.ID, p.Members)
	})
	if err != nil {
		return contracts.Pool{}, mapErr("update pool", err)
	}
	return s.GetPool(ctx, p.UserID, p.ID)
}

// DeletePool implements contracts.PoolStore.
func (s *Store) DeletePool(ctx context.Context, userID, id string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM model_pools WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return mapErr("delete pool", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}
