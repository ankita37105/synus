package store

// pvault.go hosts the Private Vault tables (docs/specs/PVAULT-API.md section
// 10/12) in control.db and exposes them through contracts.PVaultProvider. The
// tables are created lazily and idempotently on first use (same pattern as
// admin.go); schema_control.sql is never edited. The query layer is shared with
// Postgres: internal/store/pvsql.
//
// Deviation from the spec text: SQLite cannot keep the composite foreign key
// (node_id, user_id) -> nodes(id, user_id) because nodes has no such unique
// key, so the node foreign key is nodes(id) only. The hub handlers verify
// node ownership before any write.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/pvsql"
)

var _ contracts.PVaultProvider = (*Store)(nil)

const schemaPVault = `
CREATE TABLE IF NOT EXISTS pv_state(
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  lock_state TEXT NOT NULL DEFAULT 'ok' CHECK (lock_state IN ('ok','reverify')),
  lock_reason TEXT NOT NULL DEFAULT '', locked_at INTEGER NOT NULL DEFAULT 0,
  strict INTEGER NOT NULL DEFAULT 0, sign_pub TEXT NOT NULL, inbox_pub TEXT NOT NULL,
  roster TEXT NOT NULL DEFAULT '', roster_sig TEXT NOT NULL DEFAULT '', roster_ts INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS pv_keywraps(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('passphrase','passkey','recovery','node','hub')),
  label TEXT NOT NULL DEFAULT '', params TEXT NOT NULL DEFAULT '{}', wrapped_uvk TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, id));
CREATE TABLE IF NOT EXISTS pv_devices(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL, name TEXT NOT NULL, pub_spki TEXT NOT NULL,
  created_at INTEGER NOT NULL, last_used_at INTEGER NOT NULL DEFAULT 0, revoked_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, id));
CREATE TABLE IF NOT EXISTS pv_items(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  type TEXT NOT NULL CHECK (type IN ('env','login','note','session','connector_dek')),
  version INTEGER NOT NULL, ct BLOB NOT NULL, wrapped_ik TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0, blind_site TEXT NOT NULL DEFAULT '',
  deleted_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, id));
CREATE INDEX IF NOT EXISTS pv_items_site_idx ON pv_items (user_id, blind_site) WHERE blind_site <> '';
CREATE TABLE IF NOT EXISTS pv_sites(
  user_id TEXT NOT NULL, blind_site TEXT NOT NULL, item_id TEXT NOT NULL,
  PRIMARY KEY (user_id, blind_site, item_id),
  FOREIGN KEY (user_id, item_id) REFERENCES pv_items(user_id, id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS pv_node_grants(
  user_id TEXT NOT NULL, item_id TEXT NOT NULL,
  node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  sealed_ik TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','applied','failed')),
  applied_version INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_id, node_id),
  FOREIGN KEY (user_id, item_id) REFERENCES pv_items(user_id, id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS pv_node_keys(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  vault_pub TEXT NOT NULL, fp TEXT NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, node_id));
CREATE TABLE IF NOT EXISTS pv_inbox(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL, node_id TEXT NOT NULL, sealed TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, id));
CREATE TABLE IF NOT EXISTS pv_peer(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  to_node TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  id TEXT NOT NULL, from_node TEXT NOT NULL, sealed TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, to_node, id));
CREATE TABLE IF NOT EXISTS pv_session_open(
  session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  scope TEXT NOT NULL CHECK (scope IN ('open','enroll')),
  open_until INTEGER NOT NULL, device_id TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS pv_handshakes(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_id TEXT NOT NULL, device_id TEXT NOT NULL, challenge TEXT NOT NULL, origin TEXT NOT NULL,
  created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, used_at INTEGER,
  sig_hash TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS pv_handshakes_exp_idx ON pv_handshakes (expires_at);
CREATE TABLE IF NOT EXISTS pv_recoveries(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL, node_id TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending','ready','failed','cancelled')),
  sealed_request TEXT NOT NULL, sealed_uvk TEXT NOT NULL DEFAULT '',
  attempts_left INTEGER NOT NULL DEFAULT 5, ready_at INTEGER NOT NULL,
  cancel_hash TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, resolved_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, id));
CREATE TABLE IF NOT EXISTS pv_session_health(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  blind_site TEXT NOT NULL, status TEXT NOT NULL CHECK (status IN ('fresh','expiring','expired')),
  captured_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, node_id, blind_site));
CREATE TABLE IF NOT EXISTS pv_site_policy(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  blind_site TEXT NOT NULL, single_session INTEGER NOT NULL DEFAULT 1, owner_node TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, blind_site));
CREATE TABLE IF NOT EXISTS pv_refresh(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  blind_site TEXT NOT NULL, node_id TEXT NOT NULL DEFAULT '', task_id TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL CHECK (state IN ('running','ok','failed')),
  error TEXT NOT NULL DEFAULT '', started_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, blind_site));
`

type pvState struct {
	mu sync.Mutex
	x  *pvsql.X
}

// pvaultSchemaDone records, per open *Store, the shared pvsql handle once the
// vault and account-security schemas are applied.
var pvaultSchemaDone sync.Map // *Store -> *pvState

func (s *Store) pvx(ctx context.Context) (*pvsql.X, error) {
	v, _ := pvaultSchemaDone.LoadOrStore(s, &pvState{})
	st := v.(*pvState)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.x != nil {
		return st.x, nil
	}
	db, err := s.adb(ctx) // sessions table (pv_session_open references it)
	if err != nil {
		return nil, err
	}
	for _, schema := range []string{schemaPVault, schemaAccountSec} {
		if _, err := db.ExecContext(ctx, schema); err != nil {
			return nil, fmt.Errorf("store: apply vault schema: %w", err)
		}
	}
	if err := upgradeKeywrapKinds(ctx, db); err != nil {
		return nil, err
	}
	st.x = pvsql.New(db, false)
	return st.x, nil
}

// upgradeKeywrapKinds rebuilds pv_keywraps when it was created before the "hub"
// kind existed (SQLite cannot alter a CHECK constraint). Idempotent; nothing
// else has a foreign key to pv_keywraps.
func upgradeKeywrapKinds(ctx context.Context, db *sql.DB) error {
	var ddl string
	if err := db.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name='pv_keywraps'`).Scan(&ddl); err != nil {
		return fmt.Errorf("store: read pv_keywraps schema: %w", err)
	}
	if strings.Contains(ddl, "'hub'") {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`ALTER TABLE pv_keywraps RENAME TO pv_keywraps_old`,
		`CREATE TABLE pv_keywraps(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('passphrase','passkey','recovery','node','hub')),
  label TEXT NOT NULL DEFAULT '', params TEXT NOT NULL DEFAULT '{}', wrapped_uvk TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, id))`,
		`INSERT INTO pv_keywraps(user_id, id, kind, label, params, wrapped_uvk, created_at)
  SELECT user_id, id, kind, label, params, wrapped_uvk, created_at FROM pv_keywraps_old`,
		`DROP TABLE pv_keywraps_old`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("store: add hub key wrap kind: %w", err)
		}
	}
	return tx.Commit()
}

// PVault implements contracts.PVaultProvider.
func (s *Store) PVault(ctx context.Context) (contracts.PVaultStore, error) {
	x, err := s.pvx(ctx)
	if err != nil {
		return nil, err
	}
	return x, nil
}
