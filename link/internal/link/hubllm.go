package link

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	if h.taskProvider(d) != "" {
		return nil // the run carries its own scoped token (ensureTaskProvider); no node-wide entry
	}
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

// ---- per-task scoped token and pool fallbacks ----

// taskProviderID is the id of the per-task hub provider entry. Its
// X-Synus-Secret-Id header carries this id; the hub reads it as "the key this
// task's token is scoped to" (a secret id outside the token's scope is refused).
// taskProviders records the per-task entries written by this process (hubProviderKey -> struct{}).
var taskProviders sync.Map

func taskProviderID(taskID string) string { return "tk_" + taskID }

// taskProvider returns the provider id a run must use: the per-task entry when
// the hub issued a scoped token for a hub-routed key, else "" (use the secret's
// own provider).
func (h *Handler) taskProvider(d RunData) string {
	if d.LLMToken == "" || !strings.HasPrefix(d.LLMToken, vault.HubLLMTokenPrefix) || !h.usesHubProxy(d.Model.SecretID) {
		return ""
	}
	id := taskProviderID(d.TaskID)
	if !envelope.ValidID(id) {
		return ""
	}
	return id
}

// ensureTaskProvider writes the per-task hub provider entry: the hub proxy URL
// with the run's scoped token. It lives until the task ends (dropTaskProvider).
func (h *Handler) ensureTaskProvider(d RunData) error {
	id := h.taskProvider(d)
	if id == "" {
		return nil
	}
	cfg := h.files().cfg
	if cfg.HubURL == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(h.base(), 60*time.Second)
	defer cancel()
	meta := vault.ModelMeta{Provider: vault.HubProviderKind, BaseURL: vault.HubProxyURL(cfg.HubURL)}
	if err := h.Store.PutModel(ctx, id, vault.HubProviderLabel, meta, d.LLMToken); err != nil {
		h.Log.Warn("could not set up the task model route", "task_id", d.TaskID, "error", err)
		return errors.New("could not set up the hub model route on this server")
	}
	taskProviders.Store(hubProviderKey{h, id}, struct{}{})
	return nil
}

// dropTaskProvider removes the per-task entry (and with it the scoped token
// from config.yaml) when the task ends. Safe for tasks that never had one.
func (h *Handler) dropTaskProvider(taskID string) {
	if h.Store == nil || h.files() == nil {
		return
	}
	id := taskProviderID(taskID)
	if _, had := taskProviders.LoadAndDelete(hubProviderKey{h, id}); !had {
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
	defer cancel()
	if err := h.Store.Delete(ctx, id); err != nil {
		h.Log.Warn("could not remove the task model route", "task_id", taskID, "error", err)
	}
}

// fallbackProviders turns run.fallbacks into agent fallback entries: only keys
// the vault holds (sealed, server-locked); hub members are balanced by the hub
// proxy itself.
func fallbackProviders(d RunData, sealed func(secretID string) bool) []FallbackProvider {
	var out []FallbackProvider
	for _, f := range d.Fallbacks {
		if !envelope.ValidID(f.SecretID) || strings.TrimSpace(f.Model) == "" || f.SecretID == d.Model.SecretID || !sealed(f.SecretID) {
			continue
		}
		out = append(out, FallbackProvider{Provider: vault.ProviderRef(f.SecretID), Model: strings.TrimSpace(f.Model)})
	}
	return out
}

// applyPoolFallbacks writes the run's sealed pool members into the agent's
// fallback chain (and clears the managed entries for runs without any, so one
// pool's fallbacks never leak into another run). The agent has one chain per
// config, so concurrent runs of different pools on one server share it: the
// last writer wins.
func (h *Handler) applyPoolFallbacks(d RunData) {
	if h.Replay == nil || h.Store == nil {
		return
	}
	fb := fallbackProviders(d, func(id string) bool { return h.Replay.Kind(id) == envelope.KindModel })
	ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
	defer cancel()
	if err := h.Store.ApplyConfig(ctx, PushConfigData{Fallbacks: nonNilFallbacks(fb), FallbacksOnly: true}); err != nil {
		h.Log.Warn("could not update the agent fallback chain", "error", err)
	}
}

func nonNilFallbacks(fb []FallbackProvider) []FallbackProvider {
	if fb == nil {
		return []FallbackProvider{}
	}
	return fb
}
