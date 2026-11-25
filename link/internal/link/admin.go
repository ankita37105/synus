package link

// Agent admin from the panel: an allowlisted agent API proxy (agent_api, the reply rides
// in the ack as {status, body}) and allowlisted config keys (agent_config). Platform bot
// tokens (sealed platform_token secrets) are stored here too. See docs/SYNUS-API.md
// "VPS runtime frames".
//
// The agent's own API server serves everything under /v1, /api and /synus (U26 adds
// /synus/*); synus-link only checks the allowlist and forwards. Config and token writes go to
// the agent home, so on an installed node they travel through the spool like secrets do.

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/spool"
	"github.com/synus/link/internal/vault"
)

// adminCaps lists the capabilities built in this file.
func adminCaps() []string { return []string{CapAgentAPI, CapAgentConfig} }

// agentAPIRoute is one allowlisted route; a "{id}" segment matches one segment of
// [A-Za-z0-9._-]{1,128}.
type agentAPIRoute struct{ method, path string }

// agentAPIRoutes mirrors engine-go wire.AgentAPIRoutes (the hub enforces the same list) and adds
// the /synus paths the agent serves (U26). Only routes the agent really has are listed.
var agentAPIRoutes = []agentAPIRoute{
	{"GET", "/health/detailed"},
	{"GET", "/v1/models"},
	{"GET", "/api/model/options"},
	{"GET", "/v1/capabilities"},
	{"GET", "/v1/skills"},
	{"GET", "/v1/toolsets"},
	{"GET", "/api/sessions"},
	{"GET", "/api/sessions/{id}"},
	{"PATCH", "/api/sessions/{id}"},
	{"DELETE", "/api/sessions/{id}"},
	{"GET", "/api/sessions/{id}/messages"},
	{"GET", "/api/jobs"},
	{"POST", "/api/jobs"},
	{"GET", "/api/jobs/{id}"},
	{"PATCH", "/api/jobs/{id}"},
	{"DELETE", "/api/jobs/{id}"},
	{"POST", "/api/jobs/{id}/pause"},
	{"POST", "/api/jobs/{id}/resume"},
	{"POST", "/api/jobs/{id}/run"},
	{"GET", "/synus/memory"},
	{"PUT", "/synus/memory"},
	{"PUT", "/synus/memory/{id}"},
	{"GET", "/synus/doctor"},
	{"GET", "/synus/skills"},
	{"POST", "/synus/skills"},
	{"POST", "/synus/skills/install"},
	{"DELETE", "/synus/skills/{id}"},
	{"GET", "/synus/platforms"},
	{"GET", "/synus/cron/outputs"},
	{"PUT", "/synus/mcp/{id}"},
	{"DELETE", "/synus/mcp/{id}"},
}

func agentSegmentOK(s string) bool {
	if s == "" || len(s) > 128 || s == "." {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// agentAPIAllowed reports whether method+path is on the allowlist.
func agentAPIAllowed(method, path string) bool {
	if len(path) > 512 || !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.ContainsAny(path, "?#%\\") {
		return false
	}
	got := strings.Split(path[1:], "/")
	for _, r := range agentAPIRoutes {
		if r.method != method {
			continue
		}
		want := strings.Split(r.path[1:], "/")
		if len(want) != len(got) {
			continue
		}
		ok := true
		for i, w := range want {
			if w == "{id}" {
				ok = agentSegmentOK(got[i])
			} else {
				ok = w == got[i]
			}
			if !ok {
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// agentAPIQueryOK accepts a plain, bounded query string.
func agentAPIQueryOK(q string) bool {
	if len(q) > 1024 {
		return false
	}
	for _, r := range q {
		if r <= 0x20 || r == 0x7f || r == '#' {
			return false
		}
	}
	if q == "" {
		return true
	}
	_, err := url.ParseQuery(q)
	return err == nil
}

const agentAPITimeout = 60 * time.Second

func (h *Handler) handleAgentAPI(f Frame) {
	var d AgentAPIData
	if err := json.Unmarshal(f.Data, &d); err != nil {
		h.ack(f, errors.New("invalid agent_api payload"), nil)
		return
	}
	d.Method = strings.ToUpper(d.Method)
	if !agentAPIAllowed(d.Method, d.Path) {
		h.ack(f, errors.New("that agent API path is not allowed"), map[string]any{"code": CodeNotAllowed})
		return
	}
	if !agentAPIQueryOK(d.Query) {
		h.ack(f, errors.New("invalid query string"), map[string]any{"code": CodeNotAllowed})
		return
	}
	if len(d.Body) > hermes.MaxRawBody || (len(d.Body) > 0 && !json.Valid(d.Body)) {
		h.ack(f, errors.New("invalid request body"), nil)
		return
	}
	if h.Agent == nil {
		h.ack(f, errors.New("no agent on this node"), nil)
		return
	}
	body := []byte(d.Body)
	if string(body) == "null" {
		body = nil
	}
	ctx, cancel := context.WithTimeout(h.base(), agentAPITimeout)
	status, reply, err := h.Agent.Raw(ctx, d.Method, d.Path, d.Query, body)
	cancel()
	if err != nil {
		h.Log.Warn("agent_api request failed", "method", d.Method, "path", d.Path, "error", err)
		if errors.Is(err, hermes.ErrRawTooLarge) {
			h.ack(f, errors.New("the agent reply is too large"), map[string]any{"status": status})
			return
		}
		h.ack(f, errors.New("the agent did not answer"), nil)
		return
	}
	h.ack(f, nil, map[string]any{"status": status, "body": replyBody(reply)})
}

// replyBody keeps JSON replies as JSON and wraps anything else as a string.
func replyBody(b []byte) json.RawMessage {
	t := strings.TrimSpace(string(b))
	if t == "" {
		return json.RawMessage("null")
	}
	if json.Valid([]byte(t)) {
		return json.RawMessage(t)
	}
	s, _ := json.Marshal(string(b))
	return s
}

// ---- agent_config ----

// AdminStore is implemented by stores that can change the agent's config and bot tokens.
// Both DirectStore and SpoolStore do; a custom Store without it refuses these frames.
type AdminStore interface {
	// PutPlatformToken stores a gateway bot token under the allowlisted .env name.
	PutPlatformToken(ctx context.Context, id, env, token string) error
	// AgentConfig runs a get or set on the allowlisted keys.
	AgentConfig(ctx context.Context, op string, values map[string]json.RawMessage) (AgentConfigReply, error)
}

// AgentConfigReply is the data of an agent_config ack.
type AgentConfigReply struct {
	Values  map[string]json.RawMessage `json:"values,omitempty"`
	Applied []string                   `json:"applied,omitempty"`
}

const agentConfigTimeout = 5 * time.Minute

var (
	errConfigPayload = errors.New("invalid agent_config payload")
	errConfigFailed  = errors.New("could not change the agent config on the node")
	errNoAdminStore  = errors.New("this node cannot change the agent config")
)

func (h *Handler) handleAgentConfig(f Frame) {
	var d AgentConfigData
	if err := json.Unmarshal(f.Data, &d); err != nil || (d.Op != "get" && d.Op != "set") {
		h.ack(f, errConfigPayload, nil)
		return
	}
	as, ok := h.Store.(AdminStore)
	if !ok {
		h.ack(f, errNoAdminStore, map[string]any{"code": CodeNotImplemented})
		return
	}
	if d.Op == "set" {
		if len(d.Values) == 0 {
			h.ack(f, errors.New("no values to set"), nil)
			return
		}
		for k := range d.Values {
			if !vault.AgentConfigAllowed(k) {
				h.ack(f, errors.New("that config key cannot be changed: "+cleanText(k, 64)), map[string]any{"code": CodeNotAllowed})
				return
			}
		}
		if _, err := prepareGatewayBots(d.Values); err != nil {
			h.ack(f, err, map[string]any{"code": CodeNotAllowed})
			return
		}
		if err := vault.ValidateAgentConfig(d.Values); err != nil {
			h.ack(f, err, map[string]any{"code": CodeNotAllowed})
			return
		}
	} else {
		d.Values = nil
	}
	ctx, cancel := context.WithTimeout(h.base(), agentConfigTimeout)
	reply, err := as.AgentConfig(ctx, d.Op, d.Values)
	cancel()
	if err != nil {
		h.Log.Warn("agent_config failed", "op", d.Op, "error", err)
		h.ack(f, errConfigFailed, nil)
		return
	}
	extra := map[string]any{}
	if d.Op == "get" {
		if reply.Values == nil {
			reply.Values = map[string]json.RawMessage{}
		}
		extra["values"] = reply.Values
		h.ack(f, nil, extra)
		return
	}
	extra["applied"] = reply.Applied
	h.Log.Info("agent config changed", "keys", reply.Applied)
	// The agent reads config.yaml and .env at startup: restart it (after running tasks).
	// synus.gateway_bots alone needs none: the gateway re-reads it when config.yaml changes.
	if len(reply.Applied) > 0 && !noRestartKeys(reply.Applied) {
		h.agentEnvChanged()
		if h.restartIsPending() {
			extra["restart_pending"] = true
		}
	}
	h.ack(f, nil, extra)
}

// restartIsPending reports whether an agent restart is still waiting (for running tasks) or in flight.
func (h *Handler) restartIsPending() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.restartPending || h.restarting
}

// putPlatformToken stores a sealed platform_token secret (called from handlePushSecret).
func (h *Handler) putPlatformToken(ctx context.Context, id, env, token string) error {
	as, ok := h.Store.(AdminStore)
	if !ok {
		return errNoAdminStore
	}
	return as.PutPlatformToken(ctx, id, env, token)
}

// ---- stores ----

// PutPlatformToken implements AdminStore.
func (s *DirectStore) PutPlatformToken(_ context.Context, id, env, token string) error {
	return s.Vault.PutPlatformToken(id, env, token)
}

// AgentConfig implements AdminStore.
func (s *DirectStore) AgentConfig(_ context.Context, op string, values map[string]json.RawMessage) (AgentConfigReply, error) {
	return runAgentConfig(s.Vault, op, values)
}

func runAgentConfig(v *vault.Vault, op string, values map[string]json.RawMessage) (AgentConfigReply, error) {
	switch op {
	case "get":
		m, err := v.AgentConfigGet()
		return AgentConfigReply{Values: m}, err
	case "set":
		applied, err := v.AgentConfigSet(values)
		return AgentConfigReply{Applied: applied}, err
	}
	return AgentConfigReply{}, errors.New("unknown agent_config op")
}

type agentConfigArgs struct {
	Op     string                     `json:"op"`
	Values map[string]json.RawMessage `json:"values,omitempty"`
}

type platformTokenArgs struct {
	Env   string `json:"env"`
	Value string `json:"value"`
}

// PutPlatformToken implements AdminStore.
func (s *SpoolStore) PutPlatformToken(ctx context.Context, id, env, token string) error {
	args, err := json.Marshal(platformTokenArgs{Env: env, Value: token})
	if err != nil {
		return err
	}
	return s.do(ctx, spool.Job{Op: spool.OpPlatformToken, SecretID: id, Args: args})
}

// AgentConfig implements AdminStore.
func (s *SpoolStore) AgentConfig(ctx context.Context, op string, values map[string]json.RawMessage) (AgentConfigReply, error) {
	args, err := json.Marshal(agentConfigArgs{Op: op, Values: values})
	if err != nil {
		return AgentConfigReply{}, err
	}
	t := s.Timeout
	if t <= 0 {
		t = 45 * time.Minute
	}
	data, err := s.Spool.DoResult(ctx, spool.Job{Op: spool.OpAgentConfig, Args: args}, t)
	if err != nil {
		return AgentConfigReply{}, err
	}
	var r AgentConfigReply
	if len(data) > 0 {
		if err := json.Unmarshal(data, &r); err != nil {
			return AgentConfigReply{}, errors.New("apply returned an invalid config reply")
		}
	}
	return r, nil
}

// applyAdminJob runs the admin spool ops inside the agent home (the apply side, as the agent
// user). ok is false for ops that are not admin ops.
func applyAdminJob(home string, j spool.Job) (spool.Result, bool) {
	v := &vault.Vault{Home: home}
	switch j.Op {
	case spool.OpPlatformToken:
		var a platformTokenArgs
		if err := json.Unmarshal(j.Args, &a); err != nil {
			return spool.Result{Error: "invalid platform_token args"}, true
		}
		if err := v.PutPlatformToken(j.SecretID, a.Env, a.Value); err != nil {
			return spool.Result{Error: err.Error()}, true
		}
		return spool.Result{OK: true}, true
	case spool.OpAgentConfig:
		var a agentConfigArgs
		if err := json.Unmarshal(j.Args, &a); err != nil {
			return spool.Result{Error: "invalid agent_config args"}, true
		}
		reply, err := runAgentConfig(v, a.Op, a.Values)
		if err != nil {
			return spool.Result{Error: err.Error()}, true
		}
		data, _ := json.Marshal(reply)
		return spool.Result{OK: true, Data: data}, true
	}
	return spool.Result{}, false
}
