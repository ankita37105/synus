package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

const (
	maxSecretLabel      = 80
	maxSealedNodes      = 20
	minSealedBytes      = 48       // crypto_box_seal overhead: 32-byte ephemeral key + 16-byte MAC
	maxSealedBytes      = 16 << 10 // decoded ciphertext cap
	maxSecretMetaLen    = 16 << 10 // room for a sealed key's models list
	maxSecretMetaModels = 200
	maxSecretValue      = 8 << 10 // plaintext API key cap
	maxExtraHeaders     = 10
	secretTestMax       = 20 // POST /api/secrets/{id}/test per user per minute

	listModelsParallel = 4 // concurrent provider calls per GET /api/models
)

var secretIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// normalizeMeta validates kind-specific metadata and returns canonical JSON
// containing only the documented keys (so nothing secret can ride along).
func normalizeMeta(kind string, raw json.RawMessage) (json.RawMessage, string) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = json.RawMessage("{}")
	}
	if len(raw) > maxSecretMetaLen {
		return nil, "meta is too large"
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, "meta must be a JSON object"
	}
	str := func(key string, max int) (string, bool) {
		v, ok := m[key]
		if !ok {
			return "", true
		}
		s, ok := v.(string)
		if !ok || utf8.RuneCountInString(s) > max {
			return "", false
		}
		return strings.TrimSpace(s), true
	}
	out := map[string]any{}
	allowed := map[string]bool{}
	switch kind {
	case "model":
		allowed = map[string]bool{"provider": true, "base_url": true, "default_model": true,
			"storage": true, "api_style": true, "extra_headers": true, "models": true}
		prov, ok := str("provider", 40)
		if !ok || !llm.KnownProvider(prov) {
			return nil, "meta.provider must be one of openai, anthropic, openrouter, google, xai, groq, deepseek, mistral, together, fireworks, ollama, custom"
		}
		out["provider"] = prov
		storage, ok := str("storage", 10)
		if !ok || (storage != "" && storage != "hub" && storage != "node") {
			return nil, "meta.storage must be hub or node"
		}
		if storage != "" {
			out["storage"] = storage
		}
		style, ok := str("api_style", 40)
		if !ok || (style != "" && !llm.ValidStyle(style)) {
			return nil, "meta.api_style must be openai_chat, openai_responses or anthropic_messages"
		}
		bu, ok := str("base_url", 300)
		if !ok {
			return nil, "meta.base_url is invalid"
		}
		if bu != "" {
			if storage == "hub" {
				// The hub itself calls this URL: strict checks.
				norm, err := llm.ValidateBaseURL(bu)
				if err != nil {
					return nil, "meta." + err.Error()
				}
				bu = norm
			} else {
				u, err := url.Parse(bu)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
					return nil, "meta.base_url must be an http(s) URL"
				}
			}
			out["base_url"] = bu
		}
		if storage == "hub" {
			if prov == "custom" && bu == "" {
				return nil, "meta.base_url is required for a custom provider"
			}
			if style == "" {
				style = llm.DefaultStyle(prov)
				if style == "" {
					style = llm.StyleOpenAIChat
				}
			}
		}
		if style != "" {
			out["api_style"] = style
		}
		if dm, ok := str("default_model", 200); !ok {
			return nil, "meta.default_model is invalid"
		} else if dm != "" {
			out["default_model"] = dm
		}
		// models: the model ids a key sealed on a server offers (the hub never
		// sees that key, so it cannot list them itself); feeds Auto's roster.
		if raw, ok := m["models"]; ok && raw != nil {
			list, ok := raw.([]any)
			if !ok || len(list) > maxSecretMetaModels {
				return nil, "meta.models must be a list of at most 200 model ids"
			}
			var ms []string
			seen := map[string]bool{}
			for _, v := range list {
				sv, ok := v.(string)
				sv = strings.TrimSpace(sv)
				if !ok || sv == "" || utf8.RuneCountInString(sv) > 200 || strings.ContainsFunc(sv, unicode.IsControl) {
					return nil, "meta.models has an invalid model id"
				}
				if !seen[sv] {
					seen[sv] = true
					ms = append(ms, sv)
				}
			}
			if storage != "hub" && len(ms) > 0 {
				out["models"] = ms
			}
		}
		if raw, ok := m["extra_headers"]; ok {
			hm, ok := raw.(map[string]any)
			if !ok || len(hm) > maxExtraHeaders {
				return nil, "meta.extra_headers must be an object of at most 10 headers"
			}
			hs := map[string]string{}
			for k, v := range hm {
				sv, ok := v.(string)
				if !ok || !llm.ValidHeaderName(k) || len(sv) > 500 || strings.ContainsAny(sv, "\r\n") {
					return nil, "meta.extra_headers has an invalid header"
				}
				// Meta is stored and returned in plaintext: anything that looks
				// like a credential (x-goog-api-key, ocp-apim-subscription-key,
				// proxy-authorization, ...) must go in the key field instead.
				if llm.CredentialHeader(k) {
					return nil, "meta.extra_headers must not set credentials (" + k + "); use the key field"
				}
				hs[k] = sv
			}
			if len(hs) > 0 {
				out["extra_headers"] = hs
			}
		}
	case "env":
		allowed = map[string]bool{"site_url": true, "note": true}
		su, ok := str("site_url", 300)
		if !ok || su == "" {
			return nil, "meta.site_url is required"
		}
		out["site_url"] = su
		if note, ok := str("note", 500); !ok {
			return nil, "meta.note is invalid"
		} else if note != "" {
			out["note"] = note
		}
	}
	for k := range m {
		if !allowed[k] {
			return nil, "unknown meta field: " + k
		}
	}
	b, _ := json.Marshal(out)
	return b, ""
}

// checkSealed validates {node_id: base64} against the user's registered nodes
// and returns canonical (std, padded) base64 values.
func (s *server) checkSealed(ctx context.Context, userID string, in map[string]string) (map[string]string, int, string, string) {
	if len(in) > maxSealedNodes {
		return nil, http.StatusBadRequest, "invalid_sealed", "too many nodes in sealed"
	}
	out := make(map[string]string, len(in))
	for nodeID, b64 := range in {
		n, err := s.deps.Store.GetNode(ctx, userID, nodeID)
		if errors.Is(err, contracts.ErrNotFound) {
			return nil, http.StatusNotFound, "node_not_found", "sealed refers to a server that does not exist"
		}
		if err != nil {
			return nil, http.StatusInternalServerError, "internal", "could not check servers"
		}
		if n.PubKey == "" {
			return nil, http.StatusConflict, "node_not_ready", "server \"" + n.Name + "\" has not registered a key yet"
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			if raw, err = base64.RawStdEncoding.DecodeString(b64); err != nil {
				return nil, http.StatusBadRequest, "invalid_sealed", "sealed values must be base64"
			}
		}
		if len(raw) < minSealedBytes || len(raw) > maxSealedBytes {
			return nil, http.StatusBadRequest, "invalid_sealed", "sealed value has an invalid size"
		}
		out[nodeID] = base64.StdEncoding.EncodeToString(raw)
	}
	return out, 0, "", ""
}

func (s *server) kickDelivery(sealed map[string]string) {
	if s.deps.Link == nil {
		return
	}
	for nodeID := range sealed {
		s.deps.Link.DeliverPending(nodeID)
	}
}

func (s *server) handleListSecrets(w http.ResponseWriter, r *http.Request) {
	secs, err := s.deps.Store.ListSecrets(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load secrets")
		return
	}
	out := make([]wire.Secret, 0, len(secs))
	for _, sec := range secs {
		out = append(out, publicSecret(sec))
	}
	writeJSON(w, http.StatusOK, map[string]any{"secrets": out})
}

func (s *server) handleCreateSecret(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in struct {
		ID     string            `json:"id"`
		Kind   string            `json:"kind"`
		Label  string            `json:"label"`
		Meta   json.RawMessage   `json:"meta"`
		Sealed map[string]string `json:"sealed"`
		Value  string            `json:"value"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	// The browser generates the id and binds it inside the sealed envelope, so
	// the hub cannot swap which secret a ciphertext belongs to.
	if !secretIDPattern.MatchString(in.ID) {
		writeErrCode(w, http.StatusBadRequest, "invalid_id", "id is required (1-64 of A-Z a-z 0-9 _ -)")
		return
	}
	if in.Kind != "model" && in.Kind != "env" {
		writeErrCode(w, http.StatusBadRequest, "invalid_kind", "kind must be model or env")
		return
	}
	label := strings.TrimSpace(in.Label)
	if label == "" || utf8.RuneCountInString(label) > maxSecretLabel {
		writeErrCode(w, http.StatusBadRequest, "invalid_label", "label must be 1-80 characters")
		return
	}
	meta, msg := normalizeMeta(in.Kind, in.Meta)
	if msg != "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_meta", msg)
		return
	}
	if in.Kind == "model" && hubkeys.ParseMeta(meta).Storage == "hub" {
		s.createHubSecret(w, r, userID, in.ID, label, meta, in.Value, len(in.Sealed) > 0)
		return
	}
	if in.Value != "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_value", "value is only accepted for secrets with meta.storage \"hub\"")
		return
	}
	if len(in.Sealed) == 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_sealed", "sealed must contain a ciphertext for at least one server")
		return
	}
	sealed, status, code, emsg := s.checkSealed(r.Context(), userID, in.Sealed)
	if sealed == nil {
		writeErrCode(w, status, code, emsg)
		return
	}
	sec, err := s.deps.Store.CreateSecret(r.Context(), contracts.Secret{ID: in.ID, UserID: userID, Kind: in.Kind, Label: label, Meta: meta}, sealed)
	if errors.Is(err, contracts.ErrConflict) {
		writeErrCode(w, http.StatusConflict, "id_taken", "that secret id is already in use")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save secret")
		return
	}
	s.kickDelivery(sealed)
	writeJSON(w, http.StatusCreated, map[string]any{"secret": publicSecret(sec)})
}

func (s *server) handleUpdateSecret(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in struct {
		Label  *string           `json:"label"`
		Meta   json.RawMessage   `json:"meta"`
		Sealed map[string]string `json:"sealed"`
		Value  string            `json:"value"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	cur, err := s.deps.Store.GetSecret(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "secret_not_found", "no such secret")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load secret")
		return
	}
	hub := cur.Kind == "model" && hubkeys.ParseMeta(cur.Meta).Storage == "hub"
	if in.Label == nil && len(in.Meta) == 0 && len(in.Sealed) == 0 && in.Value == "" {
		writeErrCode(w, http.StatusBadRequest, "nothing_to_update", "provide label, meta, value and/or sealed")
		return
	}
	if hub && len(in.Sealed) > 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_sealed", "hub-stored secrets take value, not sealed")
		return
	}
	if !hub && in.Value != "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_value", "value is only accepted for secrets with meta.storage \"hub\"")
		return
	}
	if hub && s.deps.HubKeys == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "hub_keys_unavailable", "hub-stored keys are not available")
		return
	}
	if in.Value != "" && !validKeyValue(in.Value) {
		writeErrCode(w, http.StatusBadRequest, "invalid_value", "value must be a non-empty API key of at most 8 KB")
		return
	}
	var label *string
	if in.Label != nil {
		l := strings.TrimSpace(*in.Label)
		if l == "" || utf8.RuneCountInString(l) > maxSecretLabel {
			writeErrCode(w, http.StatusBadRequest, "invalid_label", "label must be 1-80 characters")
			return
		}
		label = &l
	}
	var meta json.RawMessage
	if len(in.Meta) > 0 {
		m, msg := normalizeMeta(cur.Kind, in.Meta)
		if msg != "" {
			writeErrCode(w, http.StatusBadRequest, "invalid_meta", msg)
			return
		}
		if cur.Kind == "model" && hubkeys.ParseMeta(m).Storage != hubkeys.ParseMeta(cur.Meta).Storage {
			writeErrCode(w, http.StatusBadRequest, "invalid_meta", "meta.storage cannot be changed; create a new key instead")
			return
		}
		// The stored key is never revealed, so pointing it at a different
		// endpoint must not be possible without re-entering it: otherwise a
		// stolen session could redirect the key to any host.
		if hub && in.Value == "" && hubRoutingChanged(hubkeys.ParseMeta(cur.Meta), hubkeys.ParseMeta(m)) {
			writeErrCode(w, http.StatusBadRequest, "value_required",
				"re-enter the API key to change the provider, base URL, API style or extra headers")
			return
		}
		meta = m
	}
	var sealed map[string]string
	if len(in.Sealed) > 0 {
		var status int
		var code, emsg string
		sealed, status, code, emsg = s.checkSealed(r.Context(), userID, in.Sealed)
		if sealed == nil {
			writeErrCode(w, status, code, emsg)
			return
		}
	}
	// Store the new key before the new meta, so the old key is never sent to
	// a newly configured endpoint (not even by a run that starts in between).
	if in.Value != "" {
		if err := s.deps.HubKeys.Put(r.Context(), userID, cur.ID, in.Value); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not store the key")
			return
		}
	}
	sec, err := s.deps.Store.UpdateSecret(r.Context(), userID, cur.ID, label, meta, sealed)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "secret_not_found", "no such secret")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not update secret")
		return
	}
	if in.Value != "" {
		if got, err := s.deps.Store.GetSecret(r.Context(), userID, cur.ID); err == nil {
			sec = got
		}
	}
	if s.deps.HubKeys != nil {
		s.deps.HubKeys.Forget(cur.ID)
	}
	s.kickDelivery(sealed)
	writeJSON(w, http.StatusOK, map[string]any{"secret": publicSecret(sec)})
}

func (s *server) handleDeleteSecret(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	id := r.PathValue("id")
	nodes, err := s.deps.Store.DeleteSecret(r.Context(), userID, id)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "secret_not_found", "no such secret")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not delete secret")
		return
	}
	if s.deps.HubKeys != nil {
		s.deps.HubKeys.Forget(id)
	}
	// The store queued a delete per node; online nodes get it now, offline
	// nodes when they reconnect.
	if s.deps.Link != nil {
		for _, nodeID := range nodes {
			s.deps.Link.DeliverDeletes(nodeID)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// hubRoutingChanged reports whether new meta would send the stored key
// somewhere else or with different headers.
func hubRoutingChanged(old, cur hubkeys.Meta) bool {
	style := func(m hubkeys.Meta) string {
		if m.APIStyle != "" {
			return m.APIStyle
		}
		if s := llm.DefaultStyle(m.Provider); s != "" {
			return s
		}
		return llm.StyleOpenAIChat
	}
	if old.Provider != cur.Provider || strings.TrimRight(old.BaseURL, "/") != strings.TrimRight(cur.BaseURL, "/") || style(old) != style(cur) {
		return true
	}
	if len(old.ExtraHeaders) != len(cur.ExtraHeaders) {
		return true
	}
	for k, v := range old.ExtraHeaders {
		if nv, ok := cur.ExtraHeaders[k]; !ok || nv != v {
			return true
		}
	}
	return false
}

// publicSecret is wire.SecretOf with credential-like extra-header values
// masked (stored before such headers were rejected).
func publicSecret(sec contracts.Secret) wire.Secret {
	if sec.Kind == "model" && len(sec.Meta) > 0 {
		var m map[string]any
		if json.Unmarshal(sec.Meta, &m) == nil {
			if hs, ok := m["extra_headers"].(map[string]any); ok {
				changed := false
				for k := range hs {
					if llm.CredentialHeader(k) {
						hs[k] = "[redacted]"
						changed = true
					}
				}
				if changed {
					if b, err := json.Marshal(m); err == nil {
						sec.Meta = b
					}
				}
			}
		}
	}
	return wire.SecretOf(sec)
}

func validKeyValue(v string) bool {
	return strings.TrimSpace(v) != "" && len(v) <= maxSecretValue && !strings.ContainsAny(v, "\r\n\x00")
}

// createHubSecret stores a hub-encrypted model key. The plaintext never
// leaves this function except into HubKeys.Put.
func (s *server) createHubSecret(w http.ResponseWriter, r *http.Request, userID, id, label string, meta json.RawMessage, value string, hasSealed bool) {
	if s.deps.HubKeys == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "hub_keys_unavailable", "hub-stored keys are not available")
		return
	}
	if hasSealed {
		writeErrCode(w, http.StatusBadRequest, "invalid_sealed", "hub-stored secrets take value, not sealed")
		return
	}
	if !validKeyValue(value) {
		writeErrCode(w, http.StatusBadRequest, "invalid_value", "value must be a non-empty API key of at most 8 KB")
		return
	}
	sec, err := s.deps.Store.CreateSecret(r.Context(), contracts.Secret{ID: id, UserID: userID, Kind: "model", Label: label, Meta: meta}, nil)
	if errors.Is(err, contracts.ErrConflict) {
		writeErrCode(w, http.StatusConflict, "id_taken", "that secret id is already in use")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save secret")
		return
	}
	if err := s.deps.HubKeys.Put(r.Context(), userID, id, value); err != nil {
		_, _ = s.deps.Store.DeleteSecret(r.Context(), userID, id)
		writeErr(w, http.StatusInternalServerError, "could not store the key")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"secret": publicSecret(sec)})
}

func (s *server) handleTestSecret(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	if !s.secretTestLimiter.Allow("user:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many key tests; try again in a minute")
		return
	}
	sec, err := s.deps.Store.GetSecret(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "secret_not_found", "no such secret")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load secret")
		return
	}
	if sec.Kind != "model" || hubkeys.ParseMeta(sec.Meta).Storage != "hub" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "this key is locked to your server and cannot be tested from the hub"})
		return
	}
	if s.deps.HubKeys == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "hub_keys_unavailable", "hub-stored keys are not available")
		return
	}
	s.deps.HubKeys.Forget(sec.ID) // always a live check
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	models, err := s.deps.HubKeys.Models(ctx, userID, sec.ID)
	if err != nil {
		var le *llm.Error
		if errors.As(err, &le) && (le.Status == http.StatusNotFound || le.Status == http.StatusMethodNotAllowed) {
			// The provider simply has no model-list endpoint.
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if len(models) > 500 {
		models = models[:500]
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "models": models})
}

type modelEntry struct {
	SecretID string `json:"secret_id"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Label    string `json:"label"`
	Storage  string `json:"storage"`
	// Auto marks the virtual "auto" entry: the hub picks a model per message.
	Auto bool `json:"auto,omitempty"`
	// Pool marks a virtual entry for one of the user's model pools; Model is its alias.
	Pool bool `json:"pool,omitempty"`
}

// autoModelEntry is the virtual GET /api/models entry for the Auto model.
var autoModelEntry = modelEntry{Provider: "auto", Model: llm.AutoModel, Label: "Auto (best for each task)", Storage: "hub", Auto: true}

func (s *server) handleListModels(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	list, err := s.listModels(r.Context(), userID, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load secrets")
		return
	}
	out := []modelEntry{}
	if s.autoAvailable(r.Context(), userID, list) {
		out = append(out, autoModelEntry)
	}
	out = append(out, s.poolModelEntries(r.Context(), userID)...)
	writeJSON(w, http.StatusOK, map[string]any{"models": append(out, list...)})
}

// autoAvailable reports whether the virtual Auto entry is listed: the user has a
// model key Auto can use somewhere. That is a hub-stored key (Synus cloud, or a
// server on the hub LLM proxy) or a key sealed on (acked by) any of the user's
// servers: Auto on a server also picks among the server's own keys
// (orch.BuildAutoRoster).
func (s *server) autoAvailable(ctx context.Context, userID string, list []modelEntry) bool {
	for _, e := range list {
		if e.Storage == "hub" {
			if s.cloud != nil || s.hasProxyServer(ctx, userID) {
				return true
			}
			break
		}
	}
	secs, err := s.deps.Store.ListSecrets(ctx, userID)
	if err != nil {
		return false
	}
	for _, sec := range secs {
		if sec.Kind == "model" && hubkeys.ParseMeta(sec.Meta).Storage != "hub" && len(sec.Nodes) > 0 {
			return true
		}
	}
	return false
}

// hasProxyServer reports whether one of the user's servers can use hub-stored
// keys through the hub LLM proxy (so Auto works on server chats).
func (s *server) hasProxyServer(ctx context.Context, userID string) bool {
	nodes, err := s.deps.Store.ListNodes(ctx, userID)
	if err != nil {
		return false
	}
	for _, n := range nodes {
		if wire.HasCap(n.Caps, wire.CapHubLLM) {
			return true
		}
	}
	return false
}

// listModels lists the user's selectable models (hubOnly: hub-stored keys
// only), in key order. Hub-stored keys give their live/cached model list (or
// the default model when listing fails); node-stored keys their default model.
func (s *server) listModels(ctx context.Context, userID string, hubOnly bool) ([]modelEntry, error) {
	secs, err := s.deps.Store.ListSecrets(ctx, userID)
	if err != nil {
		return nil, err
	}
	results := make([][]modelEntry, len(secs))
	var wg sync.WaitGroup
	// One deadline for the whole listing, and at most listModelsParallel
	// provider calls at a time (failures are cached briefly by HubKeys).
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	sem := make(chan struct{}, listModelsParallel)
	for i, sec := range secs {
		if sec.Kind != "model" {
			continue
		}
		m := hubkeys.ParseMeta(sec.Meta)
		if hubOnly && m.Storage != "hub" {
			continue
		}
		entry := func(model string) modelEntry {
			return modelEntry{SecretID: sec.ID, Provider: m.Provider, Model: model, Label: sec.Label, Storage: m.Storage}
		}
		if m.Storage != "hub" || s.deps.HubKeys == nil {
			if m.DefaultModel != "" {
				results[i] = []modelEntry{entry(m.DefaultModel)}
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var models []string
			err := ctx.Err()
			select {
			case sem <- struct{}{}:
				models, err = s.deps.HubKeys.Models(ctx, userID, sec.ID)
				<-sem
			case <-ctx.Done():
			}
			if err != nil || len(models) == 0 {
				if m.DefaultModel != "" {
					results[i] = []modelEntry{entry(m.DefaultModel)}
				}
				return
			}
			if len(models) > 300 {
				models = models[:300]
			}
			for _, mo := range models {
				results[i] = append(results[i], entry(mo))
			}
		}()
	}
	wg.Wait()
	out := []modelEntry{}
	for _, rs := range results {
		out = append(out, rs...)
	}
	return out, nil
}
