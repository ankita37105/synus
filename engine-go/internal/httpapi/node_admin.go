package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Managing the agent on a server from the panel (docs/SYNUS-API.md "VPS runtime").
// All are owner-checked, rate-limited and audited; they relay over the link
// (linkhub.Hub AgentAPI / AgentConfig / Diagnostics / RestartAgent).
func (s *server) registerNodeAdmin(mux *http.ServeMux) {
	// Allowlisted agent API proxy (wire.AgentAPIRoutes): /api/nodes/{id}/agent/<path>.
	// The reply is {status, body} from the agent.
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		mux.Handle(m+" /api/nodes/{id}/agent/{path...}", s.auth(http.HandlerFunc(s.handleNodeAgentAPI)))
	}
	// Allowlisted config keys (wire.AgentConfigKeys): GET -> {values};
	// PUT {values} -> {applied, restart_pending}.
	mux.Handle("GET /api/nodes/{id}/agent-config", s.auth(http.HandlerFunc(s.handleGetAgentConfig)))
	mux.Handle("PUT /api/nodes/{id}/agent-config", s.auth(http.HandlerFunc(s.handlePutAgentConfig)))
	// Redacted logs and health: ?sections=agent_log,link_log&lines=200 -> wire.DiagnosticsReply.
	mux.Handle("GET /api/nodes/{id}/logs", s.auth(http.HandlerFunc(s.handleNodeLogs)))
	// Restart the agent: {force?} -> {restarted, deferred}.
	mux.Handle("POST /api/nodes/{id}/restart", s.auth(http.HandlerFunc(s.handleRestartNodeAgent)))
	// Gateway platform token (Telegram, Discord, ...): {platform, sealed, id, label?}.
	// The browser seals a platform_token envelope to the node key; the hub
	// stores it as a secret of kind platform_token and pushes it.
	mux.Handle("POST /api/nodes/{id}/platform-token", s.auth(http.HandlerFunc(s.handlePlatformToken)))
	mux.Handle("DELETE /api/nodes/{id}/platform-token/{platform}", s.auth(http.HandlerFunc(s.handleDeletePlatformToken)))
}

// Per-user-and-node limits (requests per minute).
const (
	adminAPIMax     = 120
	adminConfigMax  = 20
	adminLogsMax    = 20
	adminRestartMax = 6
	adminTokenMax   = 10
	adminWindow     = time.Minute

	maxAdminBody = wire.MaxAgentAPIBody
)

type adminLimiters struct{ api, config, logs, restart, token Limiter }

// adminLims holds the limiters per server instance (the server struct belongs
// to another unit; tests build many servers).
var adminLims sync.Map // *server -> *adminLimiters

func (s *server) adminLimits() *adminLimiters {
	if v, ok := adminLims.Load(s); ok {
		return v.(*adminLimiters)
	}
	mk := func(name string, limit int) Limiter {
		if s.deps.NewLimiter != nil {
			if l := s.deps.NewLimiter(name, limit, adminWindow); l != nil {
				return l
			}
		}
		return newRateLimiter(limit, adminWindow, loginMaxKeys)
	}
	l := &adminLimiters{
		api: mk("node_admin_api", adminAPIMax), config: mk("node_admin_config", adminConfigMax),
		logs: mk("node_admin_logs", adminLogsMax), restart: mk("node_admin_restart", adminRestartMax),
		token: mk("node_admin_token", adminTokenMax),
	}
	v, _ := adminLims.LoadOrStore(s, l)
	return v.(*adminLimiters)
}

// adminNode runs the checks every admin route shares: the link hub exists, the
// node belongs to the caller (404 otherwise), and the rate limit holds. It
// returns the user id, the node and whether the handler may go on.
func (s *server) adminNode(w http.ResponseWriter, r *http.Request, pick func(*adminLimiters) Limiter) (string, contracts.Node, bool) {
	if s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "link_unavailable", "server links are not enabled on this hub")
		return "", contracts.Node{}, false
	}
	userID := userIDFrom(r.Context())
	n, err := s.deps.Store.GetNode(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return "", n, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the server")
		return "", n, false
	}
	if !pick(s.adminLimits()).Allow(userID + "|" + n.ID) {
		w.Header().Set("Retry-After", "30")
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many requests to this server, try again in a moment")
		return "", n, false
	}
	return userID, n, true
}

// writeRelayErr maps a linkhub relay error to the contract error shape.
func writeRelayErr(w http.ResponseWriter, err error) {
	var ne *linkhub.NodeError
	switch {
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
	case errors.Is(err, linkhub.ErrOffline):
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
	case errors.Is(err, linkhub.ErrTimeout):
		writeErrCode(w, http.StatusGatewayTimeout, "node_timeout", "the server did not answer in time")
	case errors.Is(err, linkhub.ErrNotSupported), errors.Is(err, linkhub.ErrNotImplemented):
		writeErrCode(w, http.StatusNotImplemented, wire.CodeNotImplemented, "this server's link is too old for that; update the server")
	case errors.Is(err, linkhub.ErrInvalid):
		writeErrCode(w, http.StatusBadRequest, "bad_request", strings.TrimPrefix(err.Error(), linkhub.ErrInvalid.Error()+": "))
	case errors.As(err, &ne):
		switch ne.Code {
		case wire.CodeNotAllowed:
			writeErrCode(w, http.StatusForbidden, wire.CodeNotAllowed, ne.Error())
		case wire.CodeBusy:
			writeErrCode(w, http.StatusConflict, wire.CodeBusy, ne.Error())
		case wire.CodeNotImplemented:
			writeErrCode(w, http.StatusNotImplemented, wire.CodeNotImplemented, ne.Error())
		default:
			code := ne.Code
			if code == "" {
				code = "node_error"
			}
			writeErrCode(w, http.StatusBadGateway, code, ne.Error())
		}
	case errors.Is(err, context.Canceled):
		writeErrCode(w, http.StatusRequestTimeout, "canceled", "request canceled")
	default:
		log.Printf("httpapi: node admin relay: %v", err)
		writeErr(w, http.StatusBadGateway, "could not reach the server")
	}
}

// handleNodeAgentAPI relays one allowlisted agent call. The HTTP answer is 200
// {status, body} (the agent's own status inside) so the panel can tell an agent
// refusal from a relay failure.
func (s *server) handleNodeAgentAPI(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.api })
	if !ok {
		return
	}
	path := "/" + r.PathValue("path")
	if !wire.AgentAPIAllowed(r.Method, path) {
		writeErrCode(w, http.StatusForbidden, wire.CodeNotAllowed, "that agent route is not allowed")
		return
	}
	var body json.RawMessage
	if r.Method != http.MethodGet && r.Method != http.MethodDelete || r.ContentLength > 0 {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAdminBody))
		if err != nil {
			writeErrCode(w, http.StatusRequestEntityTooLarge, "too_large", "request body is too large")
			return
		}
		if b = bytes.TrimSpace(b); len(b) > 0 {
			if !json.Valid(b) {
				writeErrCode(w, http.StatusBadRequest, "invalid_json", "request body must be JSON")
				return
			}
			body = b
		}
	}
	rep, err := s.deps.Link.AgentAPI(r.Context(), userID, n.ID, wire.AgentAPIData{
		Method: r.Method, Path: path, Query: r.URL.RawQuery, Body: body,
	})
	if err != nil {
		writeRelayErr(w, err)
		return
	}
	out := map[string]any{"status": rep.Status}
	if len(rep.Body) > 0 {
		out["body"] = rep.Body
	} else {
		out["body"] = nil
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetAgentConfig(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.config })
	if !ok {
		return
	}
	rep, err := s.deps.Link.AgentConfig(r.Context(), userID, n.ID, wire.AgentConfigData{Op: "get"})
	if err != nil {
		writeRelayErr(w, err)
		return
	}
	if rep.Values == nil {
		rep.Values = map[string]json.RawMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"values": rep.Values})
}

func (s *server) handlePutAgentConfig(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.config })
	if !ok {
		return
	}
	var in struct {
		Values map[string]json.RawMessage `json:"values"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if len(in.Values) == 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_value", "values must name at least one setting")
		return
	}
	for k := range in.Values {
		if k == wire.GatewayBotsKey { // hub-managed: PUT /api/nodes/{id}/gateway-bots chooses the bot
			writeErrCode(w, http.StatusForbidden, wire.CodeNotAllowed, "setting "+adminClip(k, 60)+" cannot be changed from the panel")
			return
		}
		if !wire.AgentConfigKeyAllowed(k) {
			writeErrCode(w, http.StatusForbidden, wire.CodeNotAllowed, "setting "+adminClip(k, 60)+" cannot be changed from the panel")
			return
		}
		if !wire.AgentConfigValueValid(k, in.Values[k]) {
			msg := "setting " + adminClip(k, 60) + " has an invalid value"
			if k == "delegation.max_concurrent_children" {
				msg = "Helpers at once must be a whole number from 1 to 32."
			}
			writeErrCode(w, http.StatusBadRequest, "invalid_value", msg)
			return
		}
	}
	rep, err := s.deps.Link.AgentConfig(r.Context(), userID, n.ID, wire.AgentConfigData{Op: "set", Values: in.Values})
	if err != nil {
		writeRelayErr(w, err)
		return
	}
	if rep.Applied == nil {
		rep.Applied = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": rep.Applied, "restart_pending": rep.RestartPending})
}

func (s *server) handleNodeLogs(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.logs })
	if !ok {
		return
	}
	req := wire.DiagnosticsData{}
	if v := strings.TrimSpace(r.URL.Query().Get("sections")); v != "" {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				req.Sections = append(req.Sections, p)
			}
		}
	}
	if v := r.URL.Query().Get("lines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErrCode(w, http.StatusBadRequest, "invalid_value", "lines must be a positive number")
			return
		}
		req.Lines = n
	}
	rep, err := s.deps.Link.Diagnostics(r.Context(), userID, n.ID, req)
	if err != nil {
		writeRelayErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *server) handleRestartNodeAgent(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.restart })
	if !ok {
		return
	}
	var in struct {
		Force bool `json:"force"`
	}
	if !decodeJSONOptional(w, r, &in) {
		return
	}
	rep, err := s.deps.Link.RestartAgent(r.Context(), userID, n.ID, wire.RestartAgentData{Force: in.Force})
	if err != nil {
		writeRelayErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restarted": rep.Restarted, "deferred": rep.Deferred})
}

// platformEnv maps a gateway platform to the env name its token sets.
var platformEnv = map[string]string{
	"telegram":  "TELEGRAM_BOT_TOKEN",
	"discord":   "DISCORD_BOT_TOKEN",
	"slack":     "SLACK_BOT_TOKEN",
	"slack_app": "SLACK_APP_TOKEN",
}

var platformLabel = map[string]string{
	"telegram": "Telegram bot token", "discord": "Discord bot token",
	"slack": "Slack bot token", "slack_app": "Slack app token",
}

// platformSecrets lists the user's platform_token secrets for one node and platform.
func (s *server) platformSecrets(ctx context.Context, userID, nodeID, platform string) ([]contracts.Secret, error) {
	all, err := s.deps.Store.ListSecrets(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []contracts.Secret
	for _, sec := range all {
		if sec.Kind != wire.SecretKindPlatformToken {
			continue
		}
		var m struct {
			NodeID   string `json:"node_id"`
			Platform string `json:"platform"`
		}
		if json.Unmarshal(sec.Meta, &m) == nil && m.NodeID == nodeID && m.Platform == platform {
			out = append(out, sec)
		}
	}
	return out, nil
}

// handlePlatformToken stores a sealed gateway bot token for one node and pushes
// it. Body {platform, sealed, id, label?}: id is the secret id the browser bound
// inside the sealed envelope (the node rejects a mismatch), exactly as for
// POST /api/secrets. Pasting a new token replaces the earlier one.
func (s *server) handlePlatformToken(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.token })
	if !ok {
		return
	}
	var in struct {
		Platform string `json:"platform"`
		Sealed   string `json:"sealed"`
		ID       string `json:"id"`
		Label    string `json:"label"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	env, known := platformEnv[in.Platform]
	if !known {
		writeErrCode(w, http.StatusBadRequest, "invalid_platform", "platform must be telegram, discord, slack or slack_app")
		return
	}
	if !secretIDPattern.MatchString(in.ID) {
		writeErrCode(w, http.StatusBadRequest, "invalid_id", "id is required: the secret id sealed inside the envelope (1-64 of A-Z a-z 0-9 _ -)")
		return
	}
	if n.PubKey == "" {
		writeErrCode(w, http.StatusConflict, "node_not_ready", "this server has not registered a key yet")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(in.Sealed)
	if err != nil {
		if raw, err = base64.RawStdEncoding.DecodeString(in.Sealed); err != nil {
			writeErrCode(w, http.StatusBadRequest, "invalid_sealed", "sealed must be base64")
			return
		}
	}
	if len(raw) < minSealedBytes || len(raw) > maxSealedBytes {
		writeErrCode(w, http.StatusBadRequest, "invalid_sealed", "sealed value has an invalid size")
		return
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = platformLabel[in.Platform]
	}
	label = adminClip(label, maxSecretLabel)
	meta, _ := json.Marshal(map[string]string{"platform": in.Platform, "env": env, "node_id": n.ID})

	// Replace: create the new token first, push it, and only then drop the earlier
	// one(s); a failed create must not leave the node without a token.
	old, err := s.platformSecrets(r.Context(), userID, n.ID, in.Platform)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load secrets")
		return
	}
	sealed := map[string]string{n.ID: base64.StdEncoding.EncodeToString(raw)}
	sec, err := s.deps.Store.CreateSecret(r.Context(), contracts.Secret{ID: in.ID, UserID: userID, Kind: wire.SecretKindPlatformToken, Label: label, Meta: meta}, sealed)
	if errors.Is(err, contracts.ErrConflict) {
		writeErrCode(w, http.StatusConflict, "id_taken", "that secret id is already in use")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save the token")
		return
	}
	log.Printf("audit: node_admin user=%s node=%s platform_token platform=%s result=stored", userID, n.ID, in.Platform)
	s.deps.Link.DeliverPending(n.ID)
	for _, o := range old {
		if o.ID == in.ID {
			continue
		}
		if _, err := s.deps.Store.DeleteSecret(r.Context(), userID, o.ID); err != nil && !errors.Is(err, contracts.ErrNotFound) {
			log.Printf("httpapi: node %s: could not remove replaced platform token %s: %v", n.ID, o.ID, err)
		}
	}
	s.deps.Link.DeliverDeletes(n.ID)
	writeJSON(w, http.StatusAccepted, map[string]any{"secret": publicSecret(sec)})
}

// handleDeletePlatformToken removes a platform's bot token from a node.
func (s *server) handleDeletePlatformToken(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.token })
	if !ok {
		return
	}
	platform := r.PathValue("platform")
	if _, known := platformEnv[platform]; !known {
		writeErrCode(w, http.StatusBadRequest, "invalid_platform", "platform must be telegram, discord, slack or slack_app")
		return
	}
	old, err := s.platformSecrets(r.Context(), userID, n.ID, platform)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load secrets")
		return
	}
	for _, o := range old {
		if _, err := s.deps.Store.DeleteSecret(r.Context(), userID, o.ID); err != nil && !errors.Is(err, contracts.ErrNotFound) {
			writeErr(w, http.StatusInternalServerError, "could not remove the token")
			return
		}
	}
	log.Printf("audit: node_admin user=%s node=%s platform_token_delete platform=%s removed=%d", userID, n.ID, platform, len(old))
	s.deps.Link.DeliverDeletes(n.ID)
	w.WriteHeader(http.StatusNoContent)
}

func adminClip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
