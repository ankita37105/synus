package pg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

// CreateUser inserts a user and its sync counter row atomically. A duplicate
// email returns an error satisfying errors.Is(err, ErrEmailTaken).
func (s *Store) CreateUser(ctx context.Context, email, name, pwHash string) (contracts.User, error) {
	u := contracts.User{ID: newID(), Email: email, Name: name, CreatedAt: time.Now().UTC().Truncate(time.Microsecond)} // µs precision: "oldest user" ordering must not tie
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO users(id, email, name, pw_hash, created_at) VALUES($1,$2,$3,$4,$5)`,
			u.ID, u.Email, u.Name, pwHash, u.CreatedAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO user_counters(user_id) VALUES($1)`, u.ID)
		return err
	})
	if err != nil {
		return contracts.User{}, mapErr("insert user", err)
	}
	return u, nil
}

// UserByEmail returns the user and their stored password hash.
func (s *Store) UserByEmail(ctx context.Context, email string) (contracts.User, string, error) {
	var (
		u      contracts.User
		pwHash string
		cr     time.Time
	)
	err := s.pool.QueryRow(ctx,
		`SELECT id, email, name, pw_hash, created_at FROM users WHERE email = $1`, email,
	).Scan(&u.ID, &u.Email, &u.Name, &pwHash, &cr)
	if err != nil {
		return contracts.User{}, "", mapErr("user by email", err)
	}
	u.CreatedAt = cr.UTC()
	return u, pwHash, nil
}

// UserByID returns the user with the given id.
func (s *Store) UserByID(ctx context.Context, userID string) (contracts.User, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.User{}, err
	}
	var (
		u  contracts.User
		cr time.Time
	)
	err := s.pool.QueryRow(ctx,
		`SELECT id, email, name, created_at FROM users WHERE id = $1`, userID,
	).Scan(&u.ID, &u.Email, &u.Name, &cr)
	if err != nil {
		return contracts.User{}, mapErr("user by id", err)
	}
	u.CreatedAt = cr.UTC()
	return u, nil
}

// GetAgentProfile returns the profile; Exists is false (no error) when unsaved.
func (s *Store) GetAgentProfile(ctx context.Context, userID string) (contracts.AgentProfile, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.AgentProfile{}, err
	}
	var p contracts.AgentProfile
	err := s.pool.QueryRow(ctx,
		`SELECT name, shape, color FROM agent_profiles WHERE user_id = $1`, userID,
	).Scan(&p.Name, &p.Shape, &p.Color)
	if err == pgx.ErrNoRows {
		return contracts.AgentProfile{}, nil
	}
	if err != nil {
		return contracts.AgentProfile{}, mapErr("get agent profile", err)
	}
	p.Exists = true
	return p, nil
}

// SaveAgentProfile upserts the profile.
func (s *Store) SaveAgentProfile(ctx context.Context, userID string, p contracts.AgentProfile) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO agent_profiles(user_id, name, shape, color, updated_at) VALUES($1,$2,$3,$4,$5)
		 ON CONFLICT (user_id) DO UPDATE SET
		   name = EXCLUDED.name, shape = EXCLUDED.shape, color = EXCLUDED.color, updated_at = EXCLUDED.updated_at`,
		userID, p.Name, p.Shape, p.Color, nowSec())
	return mapErr("save agent profile", err)
}
