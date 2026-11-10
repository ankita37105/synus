package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/nexus/engine/internal/store"
)

// keyView is the public shape of a stored key: identity + routing only, never
// any secret material (Store.ListKeys returns rows with EncSecret cleared).
type keyView struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Provider string `json:"provider"`
}

// handleListKeys returns the caller's saved keys (BYOK + the nexus virtual key)
// without secrets, newest first per the store.
func (s *server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	keys, err := s.deps.Store.ListKeys(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not list keys")
		return
	}
	out := make([]keyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, keyView{ID: k.ID, Kind: k.Kind, Provider: k.Provider})
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
}

// handleDeleteKey removes one of the caller's keys by id. DeleteKey is scoped to
// userID in the store, so a caller can never delete another tenant's key; a
// missing id (already gone, or belonging to someone else) yields 404.
func (s *server) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	keyID := strings.TrimSpace(r.PathValue("id"))
	if keyID == "" {
		writeErr(w, http.StatusBadRequest, "key id is required")
		return
	}
	if err := s.deps.Store.DeleteKey(r.Context(), userID, keyID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "key not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not delete key")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": keyID, "deleted": true})
}
