package store

// keyd.go: SQLite side of synus-keyd (docs/specs/KEYD.md section 5): per-user
// data keys (user_deks), the credential-use log (connector_use_log), blob
// format queries for the lazy v1 -> v2 migration, and a narrow opener for the
// keyd process. Tables are created lazily and idempotently (pattern admin.go).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/synus/hub/internal/keyd"
)

var _ keyd.DB = (*Store)(nil)

const schemaKeyd = `
CREATE TABLE IF NOT EXISTS user_deks(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, ver INTEGER NOT NULL,
  dek_wrapped BLOB NOT NULL, active INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL, retired_at INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id, ver));
CREATE UNIQUE INDEX IF NOT EXISTS user_deks_active_idx ON user_deks(user_id) WHERE active=1;
CREATE TABLE IF NOT EXISTS connector_use_log(
  id INTEGER PRIMARY KEY AUTOINCREMENT, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  connector_id TEXT NOT NULL, node_id TEXT NOT NULL DEFAULT '', tool TEXT NOT NULL DEFAULT '',
  purpose TEXT NOT NULL, task_id TEXT NOT NULL DEFAULT '', ok INTEGER NOT NULL, code TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS connector_use_log_user_idx ON connector_use_log(user_id, at DESC);
CREATE INDEX IF NOT EXISTS connector_use_log_conn_idx ON connector_use_log(user_id, connector_id, at DESC);
CREATE TABLE IF NOT EXISTS keyd_leases(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, connector_id TEXT NOT NULL,
  expires_at INTEGER NOT NULL, source TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL,
  PRIMARY KEY(user_id, connector_id));
`

var (
	keydSchemaDone sync.Map // *Store -> struct{}
	keydSchemaMu   sync.Mutex
)

// kdb returns control.db with the keyd tables guaranteed to exist.
func (s *Store) kdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := keydSchemaDone.Load(s); ok {
		return s.control, nil
	}
	keydSchemaMu.Lock()
	defer keydSchemaMu.Unlock()
	if _, ok := keydSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaKeyd); err != nil {
		return nil, fmt.Errorf("store: apply keyd schema: %w", err)
	}
	keydSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// OpenKeyd opens control.db for the keyd process only: it applies no schema
// except the keyd tables and keeps no vault state. The returned Store must only
// be used through keyd.DB.
func OpenKeyd(dataDir string) (*Store, error) {
	registerDriver()
	p := filepath.Join(dataDir, "control.db")
	if _, err := os.Stat(p); err != nil {
		return nil, fmt.Errorf("store: control.db not found in %s: %w", dataDir, err)
	}
	db, err := openDB(p)
	if err != nil {
		return nil, err
	}
	// Two processes share the file: wait longer than the hub's own writers.
	if _, err := db.Exec(`PRAGMA busy_timeout=15000`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{dataDir: dataDir, control: db, vaults: make(map[string]*vaultDB)}, nil
}

// CloseKeyd closes a Store opened with OpenKeyd.
func (s *Store) CloseKeyd() error { return s.control.Close() }

// ActiveUserDEK implements keyd.DB.
func (s *Store) ActiveUserDEK(ctx context.Context, userID string) (int, []byte, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return 0, nil, err
	}
	var ver int
	var w []byte
	err = db.QueryRowContext(ctx, `SELECT ver, dek_wrapped FROM user_deks WHERE user_id = ? AND active = 1`, userID).Scan(&ver, &w)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, keyd.ErrNoDEK
	}
	return ver, w, err
}

// UserDEK implements keyd.DB.
func (s *Store) UserDEK(ctx context.Context, userID string, ver int) ([]byte, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return nil, err
	}
	var w []byte
	err = db.QueryRowContext(ctx, `SELECT dek_wrapped FROM user_deks WHERE user_id = ? AND ver = ?`, userID, ver).Scan(&w)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, keyd.ErrNoDEK
	}
	return w, err
}

// PutUserDEK implements keyd.DB.
func (s *Store) PutUserDEK(ctx context.Context, userID string, ver int, wrapped []byte) (bool, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var cur int
	switch err := tx.QueryRowContext(ctx, `SELECT ver FROM user_deks WHERE user_id = ? AND active = 1`, userID).Scan(&cur); {
	case errors.Is(err, sql.ErrNoRows):
		cur = 0
	case err != nil:
		return false, err
	}
	if cur != ver-1 { // ver 1 needs no active key; ver n needs n-1 active
		return false, nil
	}
	now := time.Now().Unix()
	if cur > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE user_deks SET active = 0, retired_at = ? WHERE user_id = ? AND ver = ?`, now, userID, cur); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_deks(user_id, ver, dek_wrapped, active, created_at) VALUES(?,?,?,1,?)`, userID, ver, wrapped, now); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// CountUserDEKs implements keyd.DB.
func (s *Store) CountUserDEKs(ctx context.Context) (int, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_deks`).Scan(&n)
	return n, err
}

// CountV1Blobs implements keyd.DB: blobs still in the legacy format.
func (s *Store) CountV1Blobs(ctx context.Context) (int, error) {
	total := 0
	for _, t := range []string{"connectors", "secret_blobs", "connector_clients"} {
		var n int
		if err := s.control.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t+` WHERE substr(blob,1,1) = x'01'`).Scan(&n); err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// ListV1Connectors implements keyd.DB.
func (s *Store) ListV1Connectors(ctx context.Context, limit int) ([]keyd.ConnRef, error) {
	rows, err := s.control.QueryContext(ctx, `SELECT user_id, id FROM connectors WHERE substr(blob,1,1) = x'01' LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []keyd.ConnRef
	for rows.Next() {
		var r keyd.ConnRef
		if err := rows.Scan(&r.UserID, &r.ID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListV1HubSecrets lists hub-stored model keys still in the legacy format.
func (s *Store) ListV1HubSecrets(ctx context.Context, limit int) ([][2]string, error) {
	rows, err := s.control.QueryContext(ctx, `SELECT user_id, secret_id FROM secret_blobs WHERE substr(blob,1,1) = x'01' LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var r [2]string
		if err := rows.Scan(&r[0], &r[1]); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpgradeHubSecret replaces a hub secret blob only if it still equals oldBlob.
func (s *Store) UpgradeHubSecret(ctx context.Context, userID, secretID string, oldBlob, newBlob []byte) (bool, error) {
	res, err := s.control.ExecContext(ctx,
		`UPDATE secret_blobs SET blob = ? WHERE secret_id = ? AND user_id = ? AND blob = ?`, newBlob, secretID, userID, oldBlob)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// NodeOwned implements keyd.DB.
func (s *Store) NodeOwned(ctx context.Context, userID, nodeID string) (bool, error) {
	var one int
	err := s.control.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id = ? AND user_id = ?`, nodeID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddUseLog implements keyd.DB.
func (s *Store) AddUseLog(ctx context.Context, e keyd.UseLogEntry) error {
	db, err := s.kdb(ctx)
	if err != nil {
		return err
	}
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	ok := 0
	if e.OK {
		ok = 1
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO connector_use_log(user_id, connector_id, node_id, tool, purpose, task_id, ok, code, at) VALUES(?,?,?,?,?,?,?,?,?)`,
		e.UserID, e.ConnectorID, e.NodeID, e.Tool, e.Purpose, e.TaskID, ok, e.Code, at.Unix())
	return err
}

// ListUseLog implements keyd.DB: newest first; connectorID "" = all of the user's.
func (s *Store) ListUseLog(ctx context.Context, userID, connectorID string, limit int) ([]keyd.UseLogEntry, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT id, user_id, connector_id, node_id, tool, purpose, task_id, ok, code, at FROM connector_use_log WHERE user_id = ?`
	args := []any{userID}
	if connectorID != "" {
		q += ` AND connector_id = ?`
		args = append(args, connectorID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []keyd.UseLogEntry
	for rows.Next() {
		var e keyd.UseLogEntry
		var ok int
		var at int64
		if err := rows.Scan(&e.ID, &e.UserID, &e.ConnectorID, &e.NodeID, &e.Tool, &e.Purpose, &e.TaskID, &ok, &e.Code, &at); err != nil {
			return nil, err
		}
		e.OK, e.At = ok != 0, time.Unix(at, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// PruneUseLog implements keyd.DB.
func (s *Store) PruneUseLog(ctx context.Context, before time.Time) (int64, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM connector_use_log WHERE at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---- keyd.LeaseRegistry: lease metadata only, never key material. The SQLite
// hub is single-replica, but keyd running as its own process shares control.db
// with the hub, so the same registry keeps both views consistent. ----

var _ keyd.LeaseRegistry = (*Store)(nil)

// PutLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) PutLeaseMeta(ctx context.Context, userID, connID string, exp time.Time, source string) error {
	db, err := s.kdb(ctx)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if _, err := db.ExecContext(ctx,
		`INSERT INTO keyd_leases(user_id, connector_id, expires_at, source, updated_at) VALUES(?,?,?,?,?)
		 ON CONFLICT(user_id, connector_id) DO UPDATE SET expires_at = excluded.expires_at, source = excluded.source, updated_at = excluded.updated_at`,
		userID, connID, exp.UnixMilli(), source, now); err != nil {
		return err
	}
	_, _ = db.ExecContext(ctx, `DELETE FROM keyd_leases WHERE expires_at < ?`, time.Now().Add(-time.Hour).UnixMilli())
	return nil
}

// GetLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) GetLeaseMeta(ctx context.Context, userID, connID string) (time.Time, string, bool, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return time.Time{}, "", false, err
	}
	var ms int64
	var src string
	err = db.QueryRowContext(ctx, `SELECT expires_at, source FROM keyd_leases WHERE user_id = ? AND connector_id = ?`, userID, connID).Scan(&ms, &src)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, "", false, nil
	}
	if err != nil {
		return time.Time{}, "", false, err
	}
	return time.UnixMilli(ms).UTC(), src, true, nil
}

// DropLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) DropLeaseMeta(ctx context.Context, userID, connID string) error {
	db, err := s.kdb(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM keyd_leases WHERE user_id = ? AND connector_id = ?`, userID, connID)
	return err
}

// CountLeaseMeta implements keyd.LeaseRegistry.
func (s *Store) CountLeaseMeta(ctx context.Context, now time.Time) (int, error) {
	db, err := s.kdb(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT count(*) FROM keyd_leases WHERE expires_at > ?`, now.UnixMilli()).Scan(&n)
	return n, err
}
