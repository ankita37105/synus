package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// ErrInsufficientCredit is returned by Debit when the balance would go negative.
var ErrInsufficientCredit = errors.New("store: insufficient credit")

// ErrNotFound is returned when a lookup finds no row.
var ErrNotFound = errors.New("store: not found")

// ErrKeyOwnership is returned by SaveKey when the supplied key id already
// belongs to a different user.
var ErrKeyOwnership = errors.New("store: key id belongs to another user")

// ErrCreditOverflow is returned by AddCredit when the resulting balance would
// exceed the int64 range.
var ErrCreditOverflow = errors.New("store: credit balance overflow")

// MaxCreditPerCall caps a single AddCredit amount (1e12 micro-USD = $1,000,000).
const MaxCreditPerCall int64 = 1_000_000_000_000

// CreateUser inserts a user and a zeroed credit row atomically.
func (s *Store) CreateUser(ctx context.Context, email, pwHash string) (contracts.User, error) {
	u := contracts.User{
		ID:        newID(),
		Email:     email,
		CreatedAt: time.Now().UTC(),
	}
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return contracts.User{}, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO users(id, email, pw_hash, created_at) VALUES(?,?,?,?)`,
		u.ID, u.Email, pwHash, u.CreatedAt.Unix(),
	); err != nil {
		return contracts.User{}, fmt.Errorf("store: insert user: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO credits(user_id, balance_microusd) VALUES(?, 0)`,
		u.ID,
	); err != nil {
		return contracts.User{}, fmt.Errorf("store: init credits: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return contracts.User{}, err
	}
	return u, nil
}

// UserByEmail returns the user and their stored password hash.
func (s *Store) UserByEmail(ctx context.Context, email string) (contracts.User, string, error) {
	var (
		u       contracts.User
		pwHash  string
		created int64
	)
	err := s.control.QueryRowContext(ctx,
		`SELECT id, email, pw_hash, created_at FROM users WHERE email = ?`,
		email,
	).Scan(&u.ID, &u.Email, &pwHash, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.User{}, "", ErrNotFound
	}
	if err != nil {
		return contracts.User{}, "", err
	}
	u.CreatedAt = time.Unix(created, 0).UTC()
	return u, pwHash, nil
}

// CreditBalance returns the user's balance in micro-USD (0 if no row yet).
func (s *Store) CreditBalance(ctx context.Context, userID string) (int64, error) {
	if err := validateUserID(userID); err != nil {
		return 0, err
	}
	var bal int64
	err := s.control.QueryRowContext(ctx,
		`SELECT balance_microusd FROM credits WHERE user_id = ?`,
		userID,
	).Scan(&bal)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return bal, nil
}

// Debit subtracts microUSD from the user's balance, failing atomically if the
// balance is insufficient. A zero or negative amount is a no-op error.
func (s *Store) Debit(ctx context.Context, userID string, microUSD int64) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if microUSD <= 0 {
		return fmt.Errorf("store: debit amount must be positive")
	}
	res, err := s.control.ExecContext(ctx,
		`UPDATE credits SET balance_microusd = balance_microusd - ?
		 WHERE user_id = ? AND balance_microusd >= ?`,
		microUSD, userID, microUSD,
	)
	if err != nil {
		return fmt.Errorf("store: debit: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrInsufficientCredit
	}
	return nil
}

// AddCredit increases a user's balance by microUSD, creating the credits row
// if it does not exist yet (upsert). Used for top-ups, purchases, and refunding
// an unused pre-authorization hold.
func (s *Store) AddCredit(ctx context.Context, userID string, microUSD int64) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if microUSD <= 0 {
		return fmt.Errorf("store: credit amount must be positive")
	}
	if microUSD > MaxCreditPerCall {
		return fmt.Errorf("store: credit amount %d exceeds per-call cap %d", microUSD, MaxCreditPerCall)
	}
	// The WHERE guard makes the overflow check atomic with the update: SQLite
	// would otherwise silently promote an overflowing sum to REAL.
	res, err := s.control.ExecContext(ctx,
		`INSERT INTO credits(user_id, balance_microusd) VALUES(?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET
		   balance_microusd = balance_microusd + excluded.balance_microusd
		 WHERE credits.balance_microusd <= ?`,
		userID, microUSD, math.MaxInt64-microUSD,
	)
	if err != nil {
		return fmt.Errorf("store: add credit: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrCreditOverflow
	}
	return nil
}

// ListKeys returns the user's stored keys with secret material cleared.
func (s *Store) ListKeys(ctx context.Context, userID string) ([]contracts.APIKey, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.control.QueryContext(ctx,
		`SELECT id, user_id, kind, provider FROM api_keys
		 WHERE user_id = ? ORDER BY created_at DESC, rowid DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list keys: %w", err)
	}
	defer rows.Close()
	var out []contracts.APIKey
	for rows.Next() {
		var k contracts.APIKey
		if err := rows.Scan(&k.ID, &k.UserID, &k.Kind, &k.Provider); err != nil {
			return nil, err
		}
		out = append(out, k) // EncSecret intentionally left nil
	}
	return out, rows.Err()
}

// DeleteKey removes one of the user's keys by id (scoped to userID so a caller
// cannot delete another tenant's key).
func (s *Store) DeleteKey(ctx context.Context, userID, keyID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	res, err := s.control.ExecContext(ctx,
		`DELETE FROM api_keys WHERE id = ? AND user_id = ?`,
		keyID, userID,
	)
	if err != nil {
		return fmt.Errorf("store: delete key: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordUsage appends a metering row. A missing ID or timestamp is filled in.
func (s *Store) RecordUsage(ctx context.Context, u contracts.Usage) error {
	if err := validateUserID(u.UserID); err != nil {
		return err
	}
	if u.ID == "" {
		u.ID = newID()
	}
	if u.At.IsZero() {
		u.At = time.Now().UTC()
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO usage(id, user_id, model, in_tok, out_tok, cost_microusd, at)
		 VALUES(?,?,?,?,?,?,?)`,
		u.ID, u.UserID, u.Model, u.InTok, u.OutTok, u.CostMicroUSD, u.At.Unix(),
	)
	if err != nil {
		return fmt.Errorf("store: record usage: %w", err)
	}
	return nil
}

// SaveKey seals the provided secret (k.EncSecret holds the plaintext key
// material on input) with AES-GCM and stores it. A missing ID is generated.
func (s *Store) SaveKey(ctx context.Context, k contracts.APIKey) error {
	if err := validateUserID(k.UserID); err != nil {
		return err
	}
	if k.ID == "" {
		k.ID = newID()
	}
	sealed, err := s.seal(k.EncSecret)
	if err != nil {
		return err
	}
	// The upsert only updates a row the caller already owns; a conflicting id
	// owned by another tenant leaves the row untouched and affects 0 rows.
	res, err := s.control.ExecContext(ctx,
		`INSERT INTO api_keys(id, user_id, kind, provider, enc_secret, created_at)
		 VALUES(?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   kind=excluded.kind, provider=excluded.provider, enc_secret=excluded.enc_secret
		 WHERE api_keys.user_id = excluded.user_id`,
		k.ID, k.UserID, k.Kind, k.Provider, sealed, time.Now().UTC().Unix(),
	)
	if err != nil {
		return fmt.Errorf("store: save key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrKeyOwnership
	}
	return nil
}

// ResolveKey returns the most recently stored key for (userID, provider) with
// its secret decrypted back into EncSecret.
func (s *Store) ResolveKey(ctx context.Context, userID, provider string) (contracts.APIKey, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.APIKey{}, err
	}
	var (
		k      contracts.APIKey
		sealed []byte
	)
	err := s.control.QueryRowContext(ctx,
		`SELECT id, user_id, kind, provider, enc_secret
		 FROM api_keys
		 WHERE user_id = ? AND provider = ?
		 ORDER BY created_at DESC, rowid DESC
		 LIMIT 1`,
		userID, provider,
	).Scan(&k.ID, &k.UserID, &k.Kind, &k.Provider, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.APIKey{}, ErrNotFound
	}
	if err != nil {
		return contracts.APIKey{}, err
	}
	plain, err := s.open(sealed)
	if err != nil {
		return contracts.APIKey{}, err
	}
	k.EncSecret = plain
	return k, nil
}
