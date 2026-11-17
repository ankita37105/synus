package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/synus/hub/internal/connectors"
)

// registerConnectors mounts the Connectors (v3.2) routes. Without
// Deps.Connectors they all answer 503, except the OAuth callback which
// redirects back to the settings page with an error.
func (s *server) registerConnectors(mux *http.ServeMux) {
	mux.Handle("GET /api/connectors", s.auth(http.HandlerFunc(s.handleListConnectors)))
	mux.Handle("GET /api/connectors/catalog", s.auth(http.HandlerFunc(s.handleConnectorCatalog)))
	mux.Handle("POST /api/connectors/catalog/{id}/connect", s.auth(http.HandlerFunc(s.handleCatalogConnect)))
	mux.Handle("POST /api/connectors/mcp", s.auth(http.HandlerFunc(s.handleAddMCP)))
	mux.Handle("POST /api/connectors/{type}/start", s.auth(http.HandlerFunc(s.handleConnectorStart)))
	mux.Handle("DELETE /api/connectors/{id}", s.auth(http.HandlerFunc(s.handleDeleteConnector)))
	mux.Handle("PATCH /api/connectors/{id}", s.auth(http.HandlerFunc(s.handlePatchConnector)))
	mux.Handle("POST /api/connectors/{id}/test", s.auth(http.HandlerFunc(s.handleTestConnector)))
	// The browser lands here from the provider. The session cookie is
	// SameSite=Strict and therefore absent on this cross-site redirect; the
	// single-use state plus the oauthBindingCookie nonce (set when the flow
	// was started) tie the callback to the browser session that started it.
	mux.HandleFunc("GET /api/connectors/oauth/callback", s.handleConnectorCallback)
	s.registerKeyd(mux)
}

// OAuth browser binding. /start answers with a short-lived HttpOnly,
// SameSite=Lax cookie holding a random nonce (Lax so it survives the
// top-level redirect back from the provider). The manager stores the nonce
// hash with the state; the callback must present the same nonce, so an
// authorization URL started by an attacker cannot be completed in a
// victim's browser (connected-account CSRF / account injection).
//
// Over HTTPS (and on localhost) the cookie uses the __Host- prefix, so a
// sibling subdomain cannot plant its own nonce (cookie tossing).
const (
	oauthBindingCookie       = "synus_oauth"
	oauthBindingCookieSecure = "__Host-synus_oauth"
	oauthBindingLen          = 43 // base64url of 32 random bytes
)

func oauthCookieName(r *http.Request) (string, bool) {
	if isHTTPS(r) || isLocalhost(r) {
		return oauthBindingCookieSecure, true
	}
	return oauthBindingCookie, false
}

func validBindingNonce(v string) bool {
	if len(v) != oauthBindingLen {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(v)
	return err == nil
}

// oauthBinding returns the browser's OAuth nonce, minting one when the
// request carries none, and (re)sets the cookie. Reusing an existing nonce
// keeps several flows started from different tabs valid.
func oauthBinding(w http.ResponseWriter, r *http.Request) string {
	name, secure := oauthCookieName(r)
	nonce := ""
	if c, err := r.Cookie(name); err == nil && validBindingNonce(c.Value) {
		nonce = c.Value
	} else {
		b := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, b); err != nil {
			panic("httpapi: crypto/rand: " + err.Error())
		}
		nonce = base64.RawURLEncoding.EncodeToString(b)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    nonce,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(connectors.PendingTTL / time.Second),
	})
	return nonce
}

// callbackSessionUser returns the user of a valid session cookie on the
// callback request ("" when there is none, which is the normal case).
func (s *server) callbackSessionUser(r *http.Request) string {
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	uid, _, _, err := s.signer.verifySession(c.Value)
	if err != nil {
		return ""
	}
	return uid
}

// connectorJSON is the public view of a connector. It never carries tokens or
// secrets; the MCP URL is shown without its query string (which may hold a key).
type connectorJSON struct {
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Label     string   `json:"label"`
	Status    string   `json:"status"`
	Account   string   `json:"account,omitempty"`
	Scopes    []string `json:"scopes"`
	MCPURL    string   `json:"mcp_url,omitempty"`
	MCPAuth   string   `json:"mcp_auth,omitempty"`
	CatalogID string   `json:"catalog_id,omitempty"`
	// NodeID is the server a node_local connector runs on.
	NodeID string `json:"node_id,omitempty"`
	// Private: sealed under a key only the user holds (zero-knowledge mode);
	// UnlockedUntil is the unix time the RAM lease ends (0 = locked).
	Private       bool      `json:"private"`
	UnlockedUntil int64     `json:"unlocked_until,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func toConnectorJSON(c connectors.Connector) connectorJSON {
	scopes := c.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	mcpURL := ""
	if c.MCPURL != "" {
		if u, err := url.Parse(c.MCPURL); err == nil {
			u.RawQuery, u.Fragment, u.User = "", "", nil
			mcpURL = u.String()
		}
	}
	j := connectorJSON{
		ID: c.ID, Type: c.Type, Label: c.Label, Status: c.Status, Account: c.Account, Scopes: scopes,
		MCPURL: mcpURL, MCPAuth: c.MCPAuth, CatalogID: c.CatalogID, CreatedAt: c.CreatedAt, Private: c.Private,
	}
	if c.Type == connectors.TypeNodeMCP {
		j.NodeID, j.Account = c.Account, ""
	}
	return j
}

// mgr returns the connector manager (nil when connectors are not configured).
func (s *server) mgr() *connectors.Manager {
	if s.deps.ConnectorManager != nil {
		return s.deps.ConnectorManager
	}
	if m, ok := s.deps.Connectors.(*connectors.Manager); ok {
		return m
	}
	return nil
}

func (s *server) needConnectors(w http.ResponseWriter) bool {
	if s.mgr() == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "connectors_unavailable", "connectors are not enabled on this hub")
		return false
	}
	return true
}

// writeConnectorErr maps connector errors to API errors. Messages come from
// our own error values and never include credentials.
func writeConnectorErr(w http.ResponseWriter, err error) {
	var fe *connectors.FlowError
	switch {
	case errors.As(err, &fe):
		status := http.StatusBadRequest
		switch fe.Code {
		case "public_url_required":
			status = http.StatusServiceUnavailable
		case "discovery_failed", "registration_failed", "mcp_unreachable":
			status = http.StatusBadGateway
		case "dcr_unsupported":
			status = http.StatusUnprocessableEntity
		case "label_taken":
			status = http.StatusConflict
		}
		writeErrCode(w, status, fe.Code, fe.Msg)
	case errors.Is(err, connectors.ErrKeyUnavailable):
		writeErrCode(w, http.StatusServiceUnavailable, "keyd_unavailable", "the key service is not reachable; try again shortly")
	case errors.Is(err, connectors.ErrLocked):
		writeErrCode(w, http.StatusLocked, "connector_locked", "this private connector is locked; unlock it first")
	case errors.Is(err, connectors.ErrDisabled):
		writeErrCode(w, http.StatusServiceUnavailable, "provider_disabled", "this connector is not enabled on this hub")
	case errors.Is(err, connectors.ErrLabelTaken):
		writeErrCode(w, http.StatusConflict, "label_taken", "a connector with this label already exists")
	case errors.Is(err, connectors.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "connector_not_found", "no such connector")
	case errors.Is(err, connectors.ErrNoCatalogEntry):
		writeErrCode(w, http.StatusNotFound, "catalog_entry_not_found", "no such catalog entry")
	case errors.Is(err, connectors.ErrNodeLocal):
		writeErrCode(w, http.StatusBadRequest, "node_required", "this connector runs on one of your servers: choose the server")
	case errors.Is(err, connectors.ErrNodeLocalDuplicate):
		writeErrCode(w, http.StatusConflict, "already_connected", "this connector is already connected to that server")
	case errors.Is(err, connectors.ErrInvalidArgs):
		writeErrCode(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		log.Printf("httpapi: connectors: %v", err)
		writeErrCode(w, http.StatusInternalServerError, "internal", "connector operation failed")
	}
}

func (s *server) handleListConnectors(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	list, err := s.mgr().List(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	out := make([]connectorJSON, 0, len(list))
	for _, c := range list {
		j := toConnectorJSON(c)
		if c.Private && s.deps.Keyd != nil {
			if on, exp, err := s.deps.Keyd.LeaseStatus(r.Context(), c.UserID, c.ID); err == nil && on {
				j.UnlockedUntil = exp.Unix()
			}
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": out, "available": s.mgr().Available()})
}

func (s *server) handleConnectorCatalog(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	writeJSON(w, http.StatusOK, map[string]any{"version": s.mgr().CatalogVersion(), "catalog": s.mgr().Catalog()})
}

type startBody struct {
	Scopes []string `json:"scopes"`
	Label  string   `json:"label"`
	URL    string   `json:"url"` // type mcp only
}

func (s *server) handleConnectorStart(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	userID := userIDFrom(r.Context())
	// Each start can drive several outbound discovery/registration requests
	// and stores a pending row: same budget as the other connector routes.
	if !s.secretTestLimiter.Allow("conn:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many connector requests; try again in a minute")
		return
	}
	var in startBody
	if !decodeJSONOptional(w, r, &in) {
		return
	}
	authURL, err := s.mgr().Start(r.Context(), userID, connectors.StartInput{
		Type: r.PathValue("type"), Scopes: in.Scopes, Label: in.Label, MCPURL: in.URL, Binding: oauthBinding(w, r),
	})
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"auth_url": authURL})
}

type addMCPBody struct {
	Label  string   `json:"label"`
	URL    string   `json:"url"`
	Auth   string   `json:"auth"`
	Header string   `json:"header"`
	Secret string   `json:"secret"`
	Scopes []string `json:"scopes"`
}

// handleAddMCP creates an mcp connector. With auth "oauth" it starts the
// MCP OAuth flow instead and answers {auth_url}.
func (s *server) handleAddMCP(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	userID := userIDFrom(r.Context())
	if !s.secretTestLimiter.Allow("conn:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many connector requests; try again in a minute")
		return
	}
	var in addMCPBody
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Auth == connectors.AuthOAuth {
		authURL, err := s.mgr().Start(r.Context(), userID, connectors.StartInput{
			Type: connectors.TypeMCP, MCPURL: in.URL, Label: in.Label, Scopes: in.Scopes, Binding: oauthBinding(w, r),
		})
		if err != nil {
			writeConnectorErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"auth_url": authURL})
		return
	}
	c, err := s.mgr().AddMCP(r.Context(), userID, connectors.AddMCPInput{
		Label: in.Label, URL: in.URL, Auth: in.Auth, Header: in.Header, Secret: in.Secret,
	})
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toConnectorJSON(c))
}

type catalogConnectBody struct {
	Secret string   `json:"secret"`
	Label  string   `json:"label"`
	Scopes []string `json:"scopes"`
	// Params fill the placeholders of url_template entries (e.g. {"subdomain":"acme"}).
	Params map[string]string `json:"params"`
	// node_local entries: the server to run on and the entry's env values.
	NodeID string            `json:"node_id"`
	Env    map[string]string `json:"env"`
}

func (s *server) handleCatalogConnect(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	userID := userIDFrom(r.Context())
	if !s.secretTestLimiter.Allow("conn:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many connector requests; try again in a minute")
		return
	}
	var in catalogConnectBody
	if !decodeJSONOptional(w, r, &in) {
		return
	}
	if e, cerr := s.mgr().CatalogEntry(r.PathValue("id")); cerr == nil && e.Kind == connectors.KindNodeLocal {
		s.connectNodeLocal(w, r, userID, e, in)
		return
	}
	res, err := s.mgr().ConnectCatalog(r.Context(), userID, r.PathValue("id"), connectors.CatalogConnectInput{
		Secret: in.Secret, Label: in.Label, Scopes: in.Scopes, Params: in.Params, Binding: oauthBinding(w, r),
	})
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	if res.Connector != nil {
		writeJSON(w, http.StatusCreated, toConnectorJSON(*res.Connector))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"auth_url": res.AuthURL})
}

func (s *server) handleDeleteConnector(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	if s.disconnectNodeLocal(w, r, userIDFrom(r.Context()), r.PathValue("id")) {
		return
	}
	if err := s.mgr().Delete(r.Context(), userIDFrom(r.Context()), r.PathValue("id")); err != nil {
		writeConnectorErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handlePatchConnector toggles read-only mode: {read_only: bool}.
func (s *server) handlePatchConnector(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	var in struct {
		ReadOnly *bool `json:"read_only"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.ReadOnly == nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "read_only (boolean) is required")
		return
	}
	c, err := s.mgr().SetReadOnly(r.Context(), userIDFrom(r.Context()), r.PathValue("id"), *in.ReadOnly)
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toConnectorJSON(c))
}

func (s *server) handleTestConnector(w http.ResponseWriter, r *http.Request) {
	if !s.needConnectors(w) {
		return
	}
	userID := userIDFrom(r.Context())
	if !s.secretTestLimiter.Allow("conn:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many connector tests; try again in a minute")
		return
	}
	res, err := s.mgr().Test(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleConnectorCallback finishes the OAuth flow and sends the browser back
// to the settings page: ?connected=<type> or ?error=<code>.
func (s *server) handleConnectorCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	q := url.Values{}
	if s.mgr() == nil {
		q.Set("error", "connectors_unavailable")
	} else {
		qs := r.URL.Query()
		in := connectors.CallbackInput{
			State: qs.Get("state"), Code: qs.Get("code"), Error: qs.Get("error"), Iss: qs.Get("iss"),
			SessionUser: s.callbackSessionUser(r),
		}
		name, _ := oauthCookieName(r)
		if c, err := r.Cookie(name); err == nil && validBindingNonce(c.Value) {
			in.Binding = c.Value
		}
		typ, err := s.mgr().Callback(r.Context(), in)
		var fe *connectors.FlowError
		switch {
		case err == nil:
			q.Set("connected", typ)
		case errors.As(err, &fe):
			q.Set("error", fe.Code)
		default:
			q.Set("error", "exchange_failed")
		}
	}
	http.Redirect(w, r, "/settings/connectors?"+q.Encode(), http.StatusFound)
}
