package httpapi

// keyd.go: HTTP surface of synus-keyd (docs/specs/KEYD.md section 6): the
// admin isolation report, the connector "used by" log, and the private
// (zero-knowledge) connector mode with RAM leases.

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/keyd"
)

// KeydService is what the HTTP layer needs from the key custodian.
type KeydService interface {
	// Isolation is "uid_split", "same_uid" or "in_process", plus a note for admins.
	Isolation() (mode, note string)
	Stats(ctx context.Context) (keyd.Stats, error)
	LeasePut(ctx context.Context, userID, connectorID string, dek []byte, ttl time.Duration, source string) (time.Time, error)
	LeaseDrop(ctx context.Context, userID, connectorID string) error
	LeaseStatus(ctx context.Context, userID, connectorID string) (bool, time.Time, error)
	ZKEnable(ctx context.Context, userID, connectorID string, dek []byte, ttl time.Duration) (time.Time, error)
	ZKDisable(ctx context.Context, userID, connectorID string) error
}

// useLogStore is implemented by both real stores (SQLite and Postgres).
type useLogStore interface {
	ListUseLog(ctx context.Context, userID, connectorID string, limit int) ([]keyd.UseLogEntry, error)
}

func (s *server) registerKeyd(mux *http.ServeMux) {
	mux.Handle("GET /api/connectors/audit", s.auth(http.HandlerFunc(s.handleConnectorAudit)))
	mux.Handle("GET /api/connectors/{id}/usage", s.auth(http.HandlerFunc(s.handleConnectorUsage)))
	mux.Handle("POST /api/connectors/{id}/private", s.auth(http.HandlerFunc(s.handlePrivateEnable)))
	mux.Handle("DELETE /api/connectors/{id}/private", s.auth(http.HandlerFunc(s.handlePrivateDisable)))
	mux.Handle("POST /api/connectors/{id}/unlock", s.auth(http.HandlerFunc(s.handlePrivateUnlock)))
	mux.Handle("DELETE /api/connectors/{id}/unlock", s.auth(http.HandlerFunc(s.handlePrivateLock)))
	mux.Handle("GET /api/admin/keyd", s.admin(s.handleAdminKeyd))
}

// ---- admin ----

func (s *server) handleAdminKeyd(w http.ResponseWriter, r *http.Request) {
	if s.deps.Keyd == nil {
		writeJSON(w, http.StatusOK, map[string]any{"isolation": "in_process", "degraded": true,
			"isolation_note": "the key service is not wired: keys are held by the hub process"})
		return
	}
	mode, note := s.deps.Keyd.Isolation()
	st, err := s.deps.Keyd.Stats(r.Context())
	out := map[string]any{"isolation": mode, "isolation_note": note, "degraded": mode != "uid_split"}
	if err != nil {
		out["error"] = "keyd_unavailable"
		out["isolation"] = mode
		writeJSON(w, http.StatusOK, out)
		return
	}
	out["isolation"] = st.Isolation
	out["v1_remaining"] = st.V1Remaining
	out["deks"] = st.DEKs
	out["uptime_s"] = st.UptimeS
	out["audit_drops"] = st.AuditDrops
	out["leases"] = st.Leases
	out["kek_mode"] = st.KEKMode
	if st.Isolation != "uid_split" {
		out["degraded"] = true
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- "used by" log ----

type useLogJSON struct {
	At            int64  `json:"at"` // unix seconds
	ConnectorID   string `json:"connector_id"`
	ConnectorType string `json:"connector_type,omitempty"`
	Connector     string `json:"connector,omitempty"` // label
	NodeID        string `json:"node_id"`
	NodeName      string `json:"node_name,omitempty"`
	Tool          string `json:"tool"`
	Purpose       string `json:"purpose"`
	OK            bool   `json:"ok"`
	Code          string `json:"code,omitempty"`
}

func (s *server) useLog(w http.ResponseWriter, r *http.Request, connectorID string) {
	if !s.needConnectors(w) {
		return
	}
	userID := userIDFrom(r.Context())
	ls, ok := s.deps.Store.(useLogStore)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []useLogJSON{}})
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	if connectorID == "" {
		connectorID = r.URL.Query().Get("connector_id")
	}
	list, err := s.mgr().List(r.Context(), userID)
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	byID := map[string]connectors.Connector{}
	for _, c := range list {
		byID[c.ID] = c
	}
	if connectorID != "" {
		if _, found := byID[connectorID]; !found {
			writeConnectorErr(w, connectors.ErrNotFound)
			return
		}
	}
	rows, err := ls.ListUseLog(r.Context(), userID, connectorID, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the activity log")
		return
	}
	nodeNames := map[string]string{}
	if nodes, err := s.deps.Store.ListNodes(r.Context(), userID); err == nil {
		for _, n := range nodes {
			nodeNames[n.ID] = n.Name
		}
	}
	out := make([]useLogJSON, 0, len(rows))
	for _, e := range rows {
		c := byID[e.ConnectorID]
		out = append(out, useLogJSON{
			At: e.At.Unix(), ConnectorID: e.ConnectorID, ConnectorType: c.Type, Connector: c.Label,
			NodeID: e.NodeID, NodeName: nodeNames[e.NodeID], Tool: e.Tool, Purpose: e.Purpose, OK: e.OK, Code: e.Code,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}

func (s *server) handleConnectorAudit(w http.ResponseWriter, r *http.Request) {
	s.useLog(w, r, "")
}

func (s *server) handleConnectorUsage(w http.ResponseWriter, r *http.Request) {
	s.useLog(w, r, r.PathValue("id"))
}

// ---- private (zero-knowledge) mode ----

type privateBody struct {
	Key  string `json:"key"`   // base64 of the 32 byte connector key, generated by the browser
	TTLs int    `json:"ttl_s"` // unlock duration, at most 900
}

func decodeKey(b64 string) ([]byte, bool) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		k, err = base64.RawURLEncoding.DecodeString(strings.TrimSpace(b64))
	}
	return k, err == nil && len(k) == 32
}

func (s *server) keydFor(w http.ResponseWriter) KeydService {
	if s.deps.Keyd == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "keyd_unavailable", "private mode needs the key service, which is not running on this hub")
		return nil
	}
	return s.deps.Keyd
}

func writeKeydErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, connectors.ErrKeyUnavailable):
		writeErrCode(w, http.StatusServiceUnavailable, "keyd_unavailable", "the key service is not reachable; try again shortly")
	case errors.Is(err, connectors.ErrLocked):
		writeErrCode(w, http.StatusLocked, "connector_locked", "this private connector is locked; unlock it first")
	case errors.Is(err, connectors.ErrBadBlob):
		writeErrCode(w, http.StatusForbidden, "wrong_key", "that key does not open this connector")
	case errors.Is(err, connectors.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "connector_not_found", "no such connector")
	default:
		if strings.Contains(err.Error(), "too many") {
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many requests; try again in a minute")
			return
		}
		if strings.Contains(err.Error(), "private mode") || strings.Contains(err.Error(), "not in private") {
			writeErrCode(w, http.StatusConflict, "private_mode_state", err.Error())
			return
		}
		writeConnectorErr(w, err)
	}
}

func (s *server) privateCommon(w http.ResponseWriter, r *http.Request, needKey bool) (userID, id string, key []byte, ttl time.Duration, ok bool) {
	if !s.needConnectors(w) || s.keydFor(w) == nil {
		return
	}
	userID, id = userIDFrom(r.Context()), r.PathValue("id")
	if !s.secretTestLimiter.Allow("conn:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many connector requests; try again in a minute")
		return
	}
	if needKey {
		var in privateBody
		if !decodeJSON(w, r, &in) {
			return
		}
		k, valid := decodeKey(in.Key)
		if !valid {
			writeErrCode(w, http.StatusBadRequest, "invalid_request", "key must be base64 of exactly 32 bytes")
			return
		}
		key = k
		ttl = time.Duration(in.TTLs) * time.Second
	}
	ok = true
	return
}

func (s *server) handlePrivateEnable(w http.ResponseWriter, r *http.Request) {
	userID, id, key, ttl, ok := s.privateCommon(w, r, true)
	if !ok {
		return
	}
	exp, err := s.deps.Keyd.ZKEnable(r.Context(), userID, id, key, ttl)
	clear(key)
	if err != nil {
		writeKeydErr(w, err)
		return
	}
	if m := s.mgr(); m != nil {
		m.ForgetTokens(userID, id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"private": true, "unlocked_until": exp.Unix()})
}

func (s *server) handlePrivateDisable(w http.ResponseWriter, r *http.Request) {
	userID, id, _, _, ok := s.privateCommon(w, r, false)
	if !ok {
		return
	}
	if err := s.deps.Keyd.ZKDisable(r.Context(), userID, id); err != nil {
		writeKeydErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"private": false})
}

func (s *server) handlePrivateUnlock(w http.ResponseWriter, r *http.Request) {
	userID, id, key, ttl, ok := s.privateCommon(w, r, true)
	if !ok {
		return
	}
	exp, err := s.deps.Keyd.LeasePut(r.Context(), userID, id, key, ttl, "browser")
	clear(key)
	if err != nil {
		writeKeydErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unlocked_until": exp.Unix()})
}

func (s *server) handlePrivateLock(w http.ResponseWriter, r *http.Request) {
	userID, id, _, _, ok := s.privateCommon(w, r, false)
	if !ok {
		return
	}
	if err := s.deps.Keyd.LeaseDrop(r.Context(), userID, id); err != nil {
		writeKeydErr(w, err)
		return
	}
	if m := s.mgr(); m != nil {
		m.ForgetTokens(userID, id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"unlocked_until": 0})
}
