package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// GetUserSettings returns the user's settings, or the defaults when unsaved.
func (s *Store) GetUserSettings(ctx context.Context, userID string) (contracts.UserSettings, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.UserSettings{}, err
	}
	var auto int
	err := s.control.QueryRowContext(ctx,
		`SELECT auto_update_servers FROM user_settings WHERE user_id = ?`, userID).Scan(&auto)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.DefaultUserSettings(), nil
	}
	if err != nil {
		return contracts.UserSettings{}, err
	}
	return contracts.UserSettings{AutoUpdateServers: auto != 0}, nil
}

// SaveUserSettings upserts the user's settings.
func (s *Store) SaveUserSettings(ctx context.Context, userID string, us contracts.UserSettings) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	auto := 0
	if us.AutoUpdateServers {
		auto = 1
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO user_settings(user_id, auto_update_servers, updated_at) VALUES(?,?,?)
		 ON CONFLICT(user_id) DO UPDATE SET auto_update_servers=excluded.auto_update_servers, updated_at=excluded.updated_at`,
		userID, auto, time.Now().UTC().Unix())
	if err != nil {
		return fmt.Errorf("store: save user settings: %w", err)
	}
	return nil
}
