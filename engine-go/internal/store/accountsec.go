package store

// accountsec.go hosts the account security tables (docs/specs/PVAULT-API.md
// section 11/12) in control.db: verified email, email OTPs, TOTP, backup codes,
// passkeys and WebAuthn ceremony state. Created lazily (see pvault.go); the
// query layer is shared with Postgres in internal/store/pvsql.

import (
	"context"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.AccountSecProvider = (*Store)(nil)

const schemaAccountSec = `
CREATE TABLE IF NOT EXISTS account_email(
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  email TEXT NOT NULL DEFAULT '', verified_at INTEGER NOT NULL DEFAULT 0,
  pending_email TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS account_otps(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose TEXT NOT NULL, target TEXT NOT NULL DEFAULT '', code_hash TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL,
  used_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS account_otps_user_idx ON account_otps (user_id, purpose, created_at DESC);
CREATE TABLE IF NOT EXISTS account_totp(
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  secret_enc BLOB NOT NULL, confirmed_at INTEGER NOT NULL DEFAULT 0,
  last_step INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS account_backup_codes(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  code_hash TEXT NOT NULL, used_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, code_hash));
CREATE TABLE IF NOT EXISTS account_passkeys(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL, name TEXT NOT NULL, public_key BLOB NOT NULL,
  sign_count INTEGER NOT NULL DEFAULT 0, transports TEXT NOT NULL DEFAULT '[]',
  aaguid TEXT NOT NULL DEFAULT '', prf INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, last_used_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, id));
CREATE TABLE IF NOT EXISTS account_challenges(
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL, data TEXT NOT NULL, expires_at INTEGER NOT NULL);
`

// AccountSec implements contracts.AccountSecProvider.
func (s *Store) AccountSec(ctx context.Context) (contracts.AccountSecStore, error) {
	x, err := s.pvx(ctx)
	if err != nil {
		return nil, err
	}
	return x, nil
}
