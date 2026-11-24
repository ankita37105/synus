package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// ErrNotFound is returned when a lookup finds no row.
var ErrNotFound = contracts.ErrNotFound

// CreateUser inserts a user.
func (s *Store) CreateUser(ctx context.Context, email, name, pwHash string) (contracts.User, error) {
	u := contracts.User{
		ID:        newID(),
		Email:     email,
		Name:      name,
		CreatedAt: time.Now().UTC().Truncate(time.Second),
	}
	if _, err := s.control.ExecContext(ctx,
		`INSERT INTO users(id, email, name, pw_hash, created_at) VALUES(?,?,?,?,?)`,
		u.ID, u.Email, u.Name, pwHash, u.CreatedAt.Unix(),
	); err != nil {
		return contracts.User{}, fmt.Errorf("store: insert user: %w", err)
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
		`SELECT id, email, name, pw_hash, created_at FROM users WHERE email = ?`,
		email,
	).Scan(&u.ID, &u.Email, &u.Name, &pwHash, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.User{}, "", ErrNotFound
	}
	if err != nil {
		return contracts.User{}, "", err
	}
	u.CreatedAt = time.Unix(created, 0).UTC()
	return u, pwHash, nil
}

// UserByID returns the user with the given id.
func (s *Store) UserByID(ctx context.Context, userID string) (contracts.User, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.User{}, err
	}
	var (
		u       contracts.User
		created int64
	)
	err := s.control.QueryRowContext(ctx,
		`SELECT id, email, name, created_at FROM users WHERE id = ?`, userID,
	).Scan(&u.ID, &u.Email, &u.Name, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.User{}, ErrNotFound
	}
	if err != nil {
		return contracts.User{}, err
	}
	u.CreatedAt = time.Unix(created, 0).UTC()
	return u, nil
}

// GetAgentProfile returns the user's agent profile; Exists is false (and no
// error) when none was saved yet.
func (s *Store) GetAgentProfile(ctx context.Context, userID string) (contracts.AgentProfile, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.AgentProfile{}, err
	}
	// Once the default bot exists it is the source of truth (it can be
	// renamed or re-coloured from the bots UI).
	if bp, ok, err := s.defaultBotProfile(ctx, userID); err != nil {
		return contracts.AgentProfile{}, err
	} else if ok {
		return bp, nil
	}
	var p contracts.AgentProfile
	err := s.control.QueryRowContext(ctx,
		`SELECT name, shape, color FROM agent_profiles WHERE user_id = ?`, userID,
	).Scan(&p.Name, &p.Shape, &p.Color)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.AgentProfile{}, nil
	}
	if err != nil {
		return contracts.AgentProfile{}, err
	}
	p.Exists = true
	return p, nil
}

// SaveAgentProfile upserts the user's agent profile.
func (s *Store) SaveAgentProfile(ctx context.Context, userID string, p contracts.AgentProfile) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO agent_profiles(user_id, name, shape, color, updated_at) VALUES(?,?,?,?,?)
		 ON CONFLICT(user_id) DO UPDATE SET
		   name=excluded.name, shape=excluded.shape, color=excluded.color, updated_at=excluded.updated_at`,
		userID, p.Name, p.Shape, p.Color, time.Now().UTC().Unix(),
	)
	if err != nil {
		return fmt.Errorf("store: save agent profile: %w", err)
	}
	// Compatibility shim for PUT /api/agent: mirror onto the default bot.
	if err := s.syncDefaultBotFromProfile(ctx, userID, p); err != nil {
		return fmt.Errorf("store: sync default bot: %w", err)
	}
	return nil
}
