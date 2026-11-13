package contracts

import "context"

// UserSettings are the per-user preferences. The zero value is not the default:
// use DefaultUserSettings.
type UserSettings struct {
	// AutoUpdateServers: update the user's servers automatically (never during a run).
	AutoUpdateServers bool `json:"auto_update_servers"`
}

// DefaultUserSettings is what a user who never saved settings gets.
func DefaultUserSettings() UserSettings { return UserSettings{AutoUpdateServers: true} }

// UserSettingsStore is an optional Store capability (checked by type assertion).
type UserSettingsStore interface {
	// GetUserSettings returns the defaults when nothing was saved.
	GetUserSettings(ctx context.Context, userID string) (UserSettings, error)
	SaveUserSettings(ctx context.Context, userID string, s UserSettings) error
}
