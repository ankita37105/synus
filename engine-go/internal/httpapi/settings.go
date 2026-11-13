package httpapi

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// userSettings serves the per-user settings with a short cache, so the update
// scheduler (which asks per node, under its lock) does not hit the store each time.
// Without a settings-capable store everything is the default (auto-update on).
type userSettings struct {
	st contracts.UserSettingsStore // nil: defaults only

	mu    sync.Mutex
	cache map[string]settingsEntry
}

type settingsEntry struct {
	v  contracts.UserSettings
	at time.Time
}

const settingsCacheTTL = 5 * time.Second

func newUserSettings(store any) *userSettings {
	st, _ := store.(contracts.UserSettingsStore)
	return &userSettings{st: st, cache: map[string]settingsEntry{}}
}

func (u *userSettings) get(ctx context.Context, userID string) (contracts.UserSettings, error) {
	if u.st == nil {
		return contracts.DefaultUserSettings(), nil
	}
	u.mu.Lock()
	e, ok := u.cache[userID]
	u.mu.Unlock()
	if ok && time.Since(e.at) < settingsCacheTTL {
		return e.v, nil
	}
	v, err := u.st.GetUserSettings(ctx, userID)
	if err != nil {
		return contracts.UserSettings{}, err
	}
	u.mu.Lock()
	u.cache[userID] = settingsEntry{v: v, at: time.Now()}
	u.mu.Unlock()
	return v, nil
}

func (u *userSettings) save(ctx context.Context, userID string, v contracts.UserSettings) error {
	if err := u.st.SaveUserSettings(ctx, userID, v); err != nil {
		return err
	}
	u.mu.Lock()
	u.cache[userID] = settingsEntry{v: v, at: time.Now()}
	u.mu.Unlock()
	return nil
}

// AutoUpdate implements updates.AutoUpdate.
func (u *userSettings) AutoUpdate(ctx context.Context, userID string) (bool, error) {
	v, err := u.get(ctx, userID)
	return v.AutoUpdateServers, err
}

// GET /api/me/settings.
func (s *server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	v, err := s.settings.get(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load settings")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// PATCH /api/me/settings: {"auto_update_servers": bool}; omitted fields stay as they are.
func (s *server) handlePatchSettings(w http.ResponseWriter, r *http.Request) {
	if s.settings.st == nil {
		writeErr(w, http.StatusNotImplemented, "settings are not available on this hub")
		return
	}
	var in struct {
		AutoUpdateServers *bool `json:"auto_update_servers"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.AutoUpdateServers == nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "nothing to change (auto_update_servers is required)")
		return
	}
	uid := userIDFrom(r.Context())
	cur, err := s.settings.get(r.Context(), uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load settings")
		return
	}
	cur.AutoUpdateServers = *in.AutoUpdateServers
	if err := s.settings.save(r.Context(), uid, cur); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save settings")
		return
	}
	writeJSON(w, http.StatusOK, cur)
}
