package pg

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/synus/hub/internal/contracts"
)

// GetUserSettings returns the user's settings, or the defaults when unsaved.
func (s *Store) GetUserSettings(ctx context.Context, userID string) (contracts.UserSettings, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.UserSettings{}, err
	}
	var us contracts.UserSettings
	err := s.pool.QueryRow(ctx,
		`SELECT auto_update_servers FROM user_settings WHERE user_id = $1`, userID).Scan(&us.AutoUpdateServers)
	if err == pgx.ErrNoRows {
		return contracts.DefaultUserSettings(), nil
	}
	if err != nil {
		return contracts.UserSettings{}, mapErr("get user settings", err)
	}
	return us, nil
}

// SaveUserSettings upserts the user's settings.
func (s *Store) SaveUserSettings(ctx context.Context, userID string, us contracts.UserSettings) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO user_settings(user_id, auto_update_servers, updated_at) VALUES($1,$2,now())
		 ON CONFLICT (user_id) DO UPDATE SET auto_update_servers = EXCLUDED.auto_update_servers, updated_at = now()`,
		userID, us.AutoUpdateServers)
	return mapErr("save user settings", err)
}
