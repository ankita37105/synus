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
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

const (
	maxSecretLabel   = 80
	maxSealedNodes   = 20
	minSealedBytes   = 48       // crypto_box_seal overhead: 32-byte ephemeral key + 16-byte MAC
	maxSealedBytes   = 16 << 10 // decoded ciphertext cap
	maxSecretMetaLen = 4 << 10
)

var secretIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var modelProviders = map[string]bool{
	"openai": true, "anthropic": true, "openrouter": true, "google": true, "xai": true,
	"groq": true, "deepseek": true, "mistral": true, "custom": true,
}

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
	out := map[string]string{}
	allowed := map[string]bool{}
	switch kind {
	case "model":
		allowed = map[string]bool{"provider": true, "base_url": true, "default_model": true}
		prov, ok := str("provider", 40)
		if !ok || !modelProviders[prov] {
			return nil, "meta.provider must be one of openai, anthropic, openrouter, google, xai, groq, deepseek, mistral, custom"
		}
		out["provider"] = prov
		if bu, ok := str("base_url", 300); !ok {
			return nil, "meta.base_url is invalid"
		} else if bu != "" {
			u, err := url.Parse(bu)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
				return nil, "meta.base_url must be an http(s) URL"
			}
			out["base_url"] = bu
		}
		if dm, ok := str("default_model", 200); !ok {
			return nil, "meta.default_model is invalid"
		} else if dm != "" {
			out["default_model"] = dm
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
		out = append(out, wire.SecretOf(sec))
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
	writeJSON(w, http.StatusCreated, map[string]any{"secret": wire.SecretOf(sec)})
}

func (s *server) handleUpdateSecret(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in struct {
		Label  *string           `json:"label"`
		Meta   json.RawMessage   `json:"meta"`
		Sealed map[string]string `json:"sealed"`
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
	if in.Label == nil && len(in.Meta) == 0 && len(in.Sealed) == 0 {
		writeErrCode(w, http.StatusBadRequest, "nothing_to_update", "provide label, meta and/or sealed")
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
	sec, err := s.deps.Store.UpdateSecret(r.Context(), userID, cur.ID, label, meta, sealed)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "secret_not_found", "no such secret")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not update secret")
		return
	}
	s.kickDelivery(sealed)
	writeJSON(w, http.StatusOK, map[string]any{"secret": wire.SecretOf(sec)})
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
	// The store queued a delete per node; online nodes get it now, offline
	// nodes when they reconnect.
	if s.deps.Link != nil {
		for _, nodeID := range nodes {
			s.deps.Link.DeliverDeletes(nodeID)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
