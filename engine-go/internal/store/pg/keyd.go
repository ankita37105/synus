package pg

// keyd.go: Postgres side of synus-keyd (docs/specs/KEYD.md, migration 015).

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/keyd"
)

var _ keyd.DB = (*Store)(nil)

// OpenKeyd connects for the keyd process. It is Open without River
// migrations; goose migrations are already applied by the hub that started
// keyd, so this only connects and finds nothing to do.
func OpenKeyd(ctx context.Context, databaseURL string) (*Store, error) {
	return Open(ctx, databaseURL, WithMaxConns(4))
}

// ActiveUserDEK implements keyd.DB.
func (s *Store) ActiveUserDEK(ctx context.Context, userID string) (int, []byte, error) {
	var ver int
	var w []byte
	err := s.pool.QueryRow(ctx, `SELECT ver, dek_wrapped FROM user_deks WHERE user_id = $1 AND active`, userID).Scan(&ver, &w)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, keyd.ErrNoDEK
	}
	return ver, w, mapErr("active dek", err)
}

// UserDEK implements keyd.DB.
func (s *Store) UserDEK(ctx context.Context, userID string, ver int) ([]byte, error) {
	var w []byte
	err := s.pool.QueryRow(ctx, `SELECT dek_wrapped FROM user_deks WHERE user_id = $1 AND ver = $2`, userID, ver).Scan(&w)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, keyd.ErrNoDEK
	}
	return w, mapErr("dek", err)
}

// PutUserDEK implements keyd.DB.
func (s *Store) PutUserDEK(ctx context.Context, userID string, ver int, wrapped []byte) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, mapErr("put dek", err)
	}
	defer tx.Rollback(ctx)
	cur := 0
	switch err := tx.QueryRow(ctx, `SELECT ver FROM user_deks WHERE user_id = $1 AND active FOR UPDATE`, userID).Scan(&cur); {
	case errors.Is(err, pgx.ErrNoRows):
		cur = 0
	case err != nil:
		return false, mapErr("put dek", err)
	}
	if cur != ver-1 {
		return false, nil
	}
	if cur > 0 {
		if _, err := tx.Exec(ctx, `UPDATE user_deks SET active = false, retired_at = now() WHERE user_id = $1 AND ver = $2`, userID, cur); err != nil {
			return false, mapErr("put dek", err)
		}
	}
	tag, err := tx.Exec(ctx, `INSERT INTO user_deks(user_id, ver, dek_wrapped) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, userID, ver, wrapped)
	if err != nil {
		return false, mapErr("put dek", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return false, mapErr("put dek", err)
	}
	return true, nil
}

// CountUserDEKs implements keyd.DB.
func (s *Store) CountUserDEKs(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM user_deks`).Scan(&n)
	return n, mapErr("count deks", err)
}

// CountV1Blobs implements keyd.DB: blobs still in the legacy format.
func (s *Store) CountV1Blobs(ctx context.Context) (int, error) {
	total := 0
	for _, t := range []string{"connectors", "secret_blobs", "connector_clients"} {
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM `+t+` WHERE length(blob) > 0 AND get_byte(blob, 0) = 1`).Scan(&n); err != nil {
			return 0, mapErr("count v1", err)
		}
		total += n
	}
	return total, nil
}

// ListV1Connectors implements keyd.DB.
func (s *Store) ListV1Connectors(ctx context.Context, limit int) ([]keyd.ConnRef, error) {
	rows, err := s.pool.Query(ctx, `SELECT user_id, id FROM connectors WHERE length(blob) > 0 AND get_byte(blob, 0) = 1 LIMIT $1`, limit)
	if err != nil {
		return nil, mapErr("list v1 connectors", err)
	}
	defer rows.Close()
	var out []keyd.ConnRef
	for rows.Next() {
		var r keyd.ConnRef
		if err := rows.Scan(&r.UserID, &r.ID); err != nil {
			return nil, mapErr("list v1 connectors", err)
		}
		out = append(out, r)
	}
	return out, mapErr("list v1 connectors", rows.Err())
}

// ListV1HubSecrets lists hub-stored model keys still in the legacy format.
func (s *Store) ListV1HubSecrets(ctx context.Context, limit int) ([][2]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT user_id, secret_id FROM secret_blobs WHERE length(blob) > 0 AND get_byte(blob, 0) = 1 LIMIT $1`, limit)
	if err != nil {
		return nil, mapErr("list v1 secrets", err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var r [2]string
		if err := rows.Scan(&r[0], &r[1]); err != nil {
			return nil, mapErr("list v1 secrets", err)
		}
		out = append(out, r)
	}
	return out, mapErr("list v1 secrets", rows.Err())
}

// UpgradeHubSecret replaces a hub secret blob only if it still equals oldBlob.
func (s *Store) UpgradeHubSecret(ctx context.Context, userID, secretID string, oldBlob, newBlob []byte) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE secret_blobs SET blob = $1 WHERE secret_id = $2 AND user_id = $3 AND blob = $4`, newBlob, secretID, userID, oldBlob)
	if err != nil {
		return false, mapErr("upgrade hub secret", err)
	}
	return tag.RowsAffected() > 0, nil
}

// NodeOwned implements keyd.DB.
func (s *Store) NodeOwned(ctx context.Context, userID, nodeID string) (bool, error) {
	var one int
	err := s.pool.QueryRow(ctx, `SELECT 1 FROM nodes WHERE id = $1 AND user_id = $2`, nodeID, userID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, mapErr("node owned", err)
}

// AddUseLog implements keyd.DB.
func (s *Store) AddUseLog(ctx context.Context, e keyd.UseLogEntry) error {
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO connector_use_log(user_id, connector_id, node_id, tool, purpose, task_id, ok, code, at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		e.UserID, e.ConnectorID, e.NodeID, e.Tool, e.Purpose, e.TaskID, e.OK, e.Code, at.UTC())
	return mapErr("add use log", err)
}

// ListUseLog implements keyd.DB: newest first; connectorID "" = all of the user's.
func (s *Store) ListUseLog(ctx context.Context, userID, connectorID string, limit int) ([]keyd.UseLogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT id, user_id, connector_id, node_id, tool, purpose, task_id, ok, code, at FROM connector_use_log WHERE user_id = $1`
	args := []any{userID}
	if connectorID != "" {
		q += ` AND connector_id = $2 ORDER BY id DESC LIMIT $3`
		args = append(args, connectorID, limit)
	} else {
		q += ` ORDER BY id DESC LIMIT $2`
		args = append(args, limit)
	}
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr("list use log", err)
	}
	defer rows.Close()
	var out []keyd.UseLogEntry
	for rows.Next() {
		var e keyd.UseLogEntry
		if err := rows.Scan(&e.ID, &e.UserID, &e.ConnectorID, &e.NodeID, &e.Tool, &e.Purpose, &e.TaskID, &e.OK, &e.Code, &e.At); err != nil {
			return nil, mapErr("list use log", err)
		}
		e.At = e.At.UTC()
		out = append(out, e)
	}
	return out, mapErr("list use log", rows.Err())
}

// PruneUseLog implements keyd.DB.
func (s *Store) PruneUseLog(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM connector_use_log WHERE at < $1`, before.UTC())
	if err != nil {
		return 0, mapErr("prune use log", err)
	}
	return tag.RowsAffected(), nil
}

// ---- keyd.LeaseRegistry (migration 020): lease metadata only, no keys ----

var _ keyd.LeaseRegistry = (*Store)(nil)

// PutLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) PutLeaseMeta(ctx context.Context, userID, connID string, exp time.Time, source string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO keyd_leases(user_id, connector_id, expires_at, source, updated_at) VALUES($1,$2,$3,$4,now())
		 ON CONFLICT (user_id, connector_id) DO UPDATE SET expires_at = EXCLUDED.expires_at, source = EXCLUDED.source, updated_at = now()`,
		userID, connID, exp.UTC(), source)
	if err == nil { // opportunistic cleanup of long-dead rows
		_, _ = s.pool.Exec(ctx, `DELETE FROM keyd_leases WHERE expires_at < now() - interval '1 hour'`)
	}
	return mapErr("put lease meta", err)
}

// GetLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) GetLeaseMeta(ctx context.Context, userID, connID string) (time.Time, string, bool, error) {
	var exp time.Time
	var src string
	err := s.pool.QueryRow(ctx, `SELECT expires_at, source FROM keyd_leases WHERE user_id = $1 AND connector_id = $2`, userID, connID).Scan(&exp, &src)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, "", false, nil
	}
	if err != nil {
		return time.Time{}, "", false, mapErr("get lease meta", err)
	}
	return exp.UTC(), src, true, nil
}

// DropLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) DropLeaseMeta(ctx context.Context, userID, connID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM keyd_leases WHERE user_id = $1 AND connector_id = $2`, userID, connID)
	return mapErr("drop lease meta", err)
}

// CountLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) CountLeaseMeta(ctx context.Context, now time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM keyd_leases WHERE expires_at > $1`, now.UTC()).Scan(&n)
	return n, mapErr("count lease meta", err)
}
