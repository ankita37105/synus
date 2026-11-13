package link

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/vault"
)

// Hub LLM proxy (decision 2): a run whose model.secret_id is not in this node's
// vault names a key stored on the hub. Before the run starts the link makes sure
// the agent has a provider entry (named like any model secret) that calls the
// hub's OpenAI-compatible proxy with an LLM-only hub token (fetched with the node token; never the node token itself,
// because the agent can read config.yaml) and X-Synus-Secret-Id.
// BYOK keys that live in the vault are untouched and never go through the hub.

// hubLLMCaps lists the capabilities built in this file (CapHubLLM).
func hubLLMCaps() []string { return []string{CapHubLLM} }

const hubProviderTTL = 10 * time.Minute

type hubProviderMark struct {
	token string
	url   string
	at    time.Time
}

var hubProviders sync.Map // hubProviderKey -> hubProviderMark

type hubProviderKey struct {
	h  *Handler
	id string
}

// usesHubProxy reports whether the run's key lives on the hub rather than in this vault.
func (h *Handler) usesHubProxy(secretID string) bool {
	if secretID == "" || !envelope.ValidID(secretID) || h.Replay == nil || h.files() == nil {
		return false
	}
	return h.Replay.Kind(secretID) != envelope.KindModel
}

// ensureHubProvider writes the hub proxy provider entry for the run's secret when
// it is needed and not already present (refreshed every few minutes and whenever
// the hub URL or node token changes).
func (h *Handler) ensureHubProvider(d RunData) error {
	id := d.Model.SecretID
	if !h.usesHubProxy(id) {
		return nil
	}
	cfg := h.files().cfg
	if cfg.HubURL == "" || cfg.NodeToken == "" {
		return nil
	}
	base := vault.HubProxyURL(cfg.HubURL)
	k := hubProviderKey{h, id}
	if v, ok := hubProviders.Load(k); ok {
		m := v.(hubProviderMark)
		if m.token == cfg.NodeToken && m.url == base && time.Since(m.at) < hubProviderTTL {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(h.base(), 60*time.Second)
	defer cancel()
	// The agent-readable config gets an LLM-only token, never the node token (hubllm_fetch.go).
	llmTok, err := fetchHubLLMToken(ctx, cfg.HTTP, cfg.HubURL, cfg.NodeToken)
	if err != nil {
		h.Log.Warn("could not get the hub model token", "secret_id", id, "error", err)
		return errors.New("could not set up the hub model route: the hub did not issue a model token")
	}
	meta := vault.ModelMeta{Provider: vault.HubProviderKind, BaseURL: base}
	if err := h.Store.PutModel(ctx, id, vault.HubProviderLabel, meta, llmTok); err != nil {
		h.Log.Warn("could not set up the hub model route", "secret_id", id, "error", err)
		if code, ok := vault.PublicCode(err); ok {
			return fmt.Errorf("could not set up the hub model route: %s", code)
		}
		return errors.New("could not set up the hub model route on this server")
	}
	hubProviders.Store(k, hubProviderMark{token: cfg.NodeToken, url: base, at: time.Now()})
	return nil
}
