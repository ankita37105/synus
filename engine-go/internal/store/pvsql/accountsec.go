package pvsql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/synus/hub/internal/contracts"
)

// ---- email ----

func (x *X) ASGetEmail(ctx context.Context, userID string) (contracts.AccountEmail, error) {
	var e contracts.AccountEmail
	err := x.row(ctx, x.db, `SELECT email, UNIX(verified_at), pending_email FROM account_email WHERE user_id = ?`, userID).
		Scan(&e.Email, &e.VerifiedAt, &e.PendingEmail)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.AccountEmail{}, nil
	}
	return e, err
}

func (x *X) ASSetPendingEmail(ctx context.Context, userID, pending string, now int64) error {
	_, err := x.exec(ctx, x.db,
		`INSERT INTO account_email(user_id, pending_email, updated_at) VALUES(?,?,@?)
		 ON CONFLICT(user_id) DO UPDATE SET pending_email = excluded.pending_email, updated_at = excluded.updated_at`,
		userID, pending, now)
	return err
}

func (x *X) ASVerifyEmail(ctx context.Context, userID string, now int64) (string, error) {
	var out string
	err := x.tx(ctx, func(t *sql.Tx) error {
		var pending string
		if err := x.row(ctx, t, `SELECT pending_email FROM account_email WHERE user_id = ?`, userID).Scan(&pending); err != nil {
			return mapErr(err)
		}
		if pending == "" {
			return contracts.ErrNotFound
		}
		if _, err := x.exec(ctx, t,
			`UPDATE account_email SET email = pending_email, pending_email = '', verified_at = @?, updated_at = @? WHERE user_id = ?`,
			now, now, userID); err != nil {
			return err
		}
		out = pending
		return nil
	})
	return out, err
}

// ---- OTP ----

func (x *X) ASCreateOTP(ctx context.Context, o contracts.AccountOTP) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		if _, err := x.exec(ctx, t,
			`UPDATE account_otps SET used_at = @? WHERE user_id = ? AND purpose = ? AND UNSET(used_at)`,
			o.CreatedAt, o.UserID, o.Purpose); err != nil {
			return err
		}
		_, err := x.exec(ctx, t,
			`INSERT INTO account_otps(id, user_id, purpose, target, code_hash, attempts, expires_at, created_at)
			 VALUES(?,?,?,?,?,0,@?,@?)`,
			o.ID, o.UserID, o.Purpose, o.Target, o.CodeHash, o.ExpiresAt, o.CreatedAt)
		return err
	})
}

func (x *X) ASLatestOTP(ctx context.Context, userID, purpose string, now int64) (contracts.AccountOTP, error) {
	var o contracts.AccountOTP
	err := x.row(ctx, x.db,
		`SELECT id, user_id, purpose, target, code_hash, attempts, UNIX(expires_at), UNIX(used_at), UNIX(created_at)
		 FROM account_otps WHERE user_id = ? AND purpose = ? AND UNSET(used_at) AND expires_at > @?
		 ORDER BY created_at DESC, id DESC LIMIT 1`, userID, purpose, now).
		Scan(&o.ID, &o.UserID, &o.Purpose, &o.Target, &o.CodeHash, &o.Attempts, &o.ExpiresAt, &o.UsedAt, &o.CreatedAt)
	return o, mapErr(err)
}

func (x *X) ASBumpOTP(ctx context.Context, id string) (int, error) {
	var n int
	err := x.tx(ctx, func(t *sql.Tx) error {
		if err := notFoundIfZero(x.exec(ctx, t, `UPDATE account_otps SET attempts = attempts + 1 WHERE id = ?`, id)); err != nil {
			return err
		}
		return mapErr(x.row(ctx, t, `SELECT attempts FROM account_otps WHERE id = ?`, id).Scan(&n))
	})
	return n, err
}

func (x *X) ASUseOTP(ctx context.Context, id string, now int64) (bool, error) {
	n, err := x.exec(ctx, x.db, `UPDATE account_otps SET used_at = @? WHERE id = ? AND UNSET(used_at)`, now, id)
	return n == 1, err
}

// ---- TOTP ----

func (x *X) ASPutTOTP(ctx context.Context, userID string, secretEnc []byte, now int64) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		var confirmed int64
		err := x.row(ctx, t, `SELECT UNIX(confirmed_at) FROM account_totp WHERE user_id = ?`, userID).Scan(&confirmed)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if confirmed != 0 {
			return fmt.Errorf("%w: totp already enabled", contracts.ErrConflict)
		}
		if _, err := x.exec(ctx, t, `DELETE FROM account_totp WHERE user_id = ?`, userID); err != nil {
			return err
		}
		_, err = x.exec(ctx, t, `INSERT INTO account_totp(user_id, secret_enc, created_at) VALUES(?,?,@?)`, userID, secretEnc, now)
		return err
	})
}

func (x *X) ASGetTOTP(ctx context.Context, userID string) (contracts.AccountTOTP, error) {
	var t contracts.AccountTOTP
	err := x.row(ctx, x.db, `SELECT secret_enc, UNIX(confirmed_at), last_step, UNIX(created_at) FROM account_totp WHERE user_id = ?`, userID).
		Scan(&t.SecretEnc, &t.ConfirmedAt, &t.LastStep, &t.CreatedAt)
	return t, mapErr(err)
}

func (x *X) ASConfirmTOTP(ctx context.Context, userID string, step, now int64) error {
	return notFoundIfZero(x.exec(ctx, x.db,
		`UPDATE account_totp SET confirmed_at = @?, last_step = ? WHERE user_id = ? AND UNSET(confirmed_at)`, now, step, userID))
}

func (x *X) ASAdvanceTOTPStep(ctx context.Context, userID string, step int64) (bool, error) {
	n, err := x.exec(ctx, x.db,
		`UPDATE account_totp SET last_step = ? WHERE user_id = ? AND last_step < ? AND ISSET(confirmed_at)`, step, userID, step)
	return n == 1, err
}

func (x *X) ASDeleteTOTP(ctx context.Context, userID string) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		if _, err := x.exec(ctx, t, `DELETE FROM account_backup_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		_, err := x.exec(ctx, t, `DELETE FROM account_totp WHERE user_id = ?`, userID)
		return err
	})
}

// ---- backup codes ----

func (x *X) ASReplaceBackupCodes(ctx context.Context, userID string, hashes []string) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		if _, err := x.exec(ctx, t, `DELETE FROM account_backup_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := x.exec(ctx, t, `INSERT INTO account_backup_codes(user_id, code_hash) VALUES(?,?)`, userID, h); err != nil {
				return err
			}
		}
		return nil
	})
}

func (x *X) ASUseBackupCode(ctx context.Context, userID, hash string, now int64) (bool, error) {
	n, err := x.exec(ctx, x.db,
		`UPDATE account_backup_codes SET used_at = @? WHERE user_id = ? AND code_hash = ? AND UNSET(used_at)`, now, userID, hash)
	return n == 1, err
}

func (x *X) ASBackupCodesLeft(ctx context.Context, userID string) (int, error) {
	var n int
	err := x.row(ctx, x.db, `SELECT COUNT(*) FROM account_backup_codes WHERE user_id = ? AND UNSET(used_at)`, userID).Scan(&n)
	return n, mapErr(err)
}

// ---- passkeys ----

const pkCols = `id, name, public_key, sign_count, transports, aaguid, prf, UNIX(created_at), UNIX(last_used_at)`

func (x *X) ASAddPasskey(ctx context.Context, userID string, p contracts.AccountPasskey) error {
	if p.Transports == "" {
		p.Transports = "[]"
	}
	_, err := x.exec(ctx, x.db,
		`INSERT INTO account_passkeys(user_id, id, name, public_key, sign_count, transports, aaguid, prf, created_at)
		 VALUES(?,?,?,?,?,?,?,?,@?)`,
		userID, p.ID, p.Name, nonNil(p.PublicKey), p.SignCount, p.Transports, p.AAGUID, p.PRF, p.CreatedAt)
	return err
}

func (x *X) ASListPasskeys(ctx context.Context, userID string) ([]contracts.AccountPasskey, error) {
	rs, err := x.rows(ctx, x.db, `SELECT `+pkCols+` FROM account_passkeys WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.AccountPasskey{}
	for rs.Next() {
		var p contracts.AccountPasskey
		if err := rs.Scan(&p.ID, &p.Name, &p.PublicKey, &p.SignCount, &p.Transports, &p.AAGUID, &p.PRF, &p.CreatedAt, &p.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rs.Err()
}

func (x *X) ASUpdatePasskeyUse(ctx context.Context, userID, id string, signCount, now int64) error {
	return notFoundIfZero(x.exec(ctx, x.db,
		`UPDATE account_passkeys SET sign_count = ?, last_used_at = @? WHERE user_id = ? AND id = ?`, signCount, now, userID, id))
}

func (x *X) ASDeletePasskey(ctx context.Context, userID, id string) error {
	return notFoundIfZero(x.exec(ctx, x.db, `DELETE FROM account_passkeys WHERE user_id = ? AND id = ?`, userID, id))
}

// ---- WebAuthn challenges ----

func (x *X) ASPutChallenge(ctx context.Context, c contracts.AccountChallenge) error {
	_, err := x.exec(ctx, x.db,
		`INSERT INTO account_challenges(id, user_id, kind, data, expires_at) VALUES(?,?,?,?,@?)`,
		c.ID, c.UserID, c.Kind, c.Data, c.ExpiresAt)
	return err
}

func (x *X) ASTakeChallenge(ctx context.Context, userID, id, kind string, now int64) (contracts.AccountChallenge, error) {
	var c contracts.AccountChallenge
	err := x.tx(ctx, func(t *sql.Tx) error {
		if err := x.row(ctx, t,
			`SELECT id, user_id, kind, data, UNIX(expires_at) FROM account_challenges WHERE id = ? AND user_id = ? AND kind = ? AND expires_at > @?`,
			id, userID, kind, now).Scan(&c.ID, &c.UserID, &c.Kind, &c.Data, &c.ExpiresAt); err != nil {
			return mapErr(err)
		}
		n, err := x.exec(ctx, t, `DELETE FROM account_challenges WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n != 1 {
			return contracts.ErrNotFound
		}
		return nil
	})
	return c, err
}

func (x *X) ASCleanup(ctx context.Context, now int64) error {
	if _, err := x.exec(ctx, x.db, `DELETE FROM account_challenges WHERE expires_at < @?`, now); err != nil {
		return err
	}
	_, err := x.exec(ctx, x.db, `DELETE FROM account_otps WHERE expires_at < @?`, now-86400)
	return err
}
