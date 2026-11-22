package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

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

var hubProviders sync.Map  // hubProviderKey -> hubProviderMark
var legacyRetired sync.Map // hubProviderKey -> struct{}: legacy entry already retired this process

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
		h.noteScopedHub(id) // the hub issues scoped tokens: retire any legacy node-wide entry
		return nil          // the run carries its own scoped token (ensureTaskProvider); no node-wide entry
	}
	if !h.usesHubProxy(id) {
		return nil
	}
	if h.scopedHub() {
		// This hub has issued task-scoped tokens before. The never-expiring node-wide token must
		// not be written to the agent-readable config.yaml, so a run without a scoped token fails.
		return errors.New("could not set up the hub model route: the hub did not issue a task-scoped model token")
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
	h.hubLegacy().addLegacy(id)
	hubProviders.Store(k, hubProviderMark{token: cfg.NodeToken, url: base, at: time.Now()})
	return nil
}

// ---- scoped-token support and legacy entry retirement ----

// Hubs do not announce scoped-token support in a handshake; the link learns it the first time a run
// arrives carrying a task-scoped token. That fact (and the ids of legacy node-wide hub provider
// entries this link wrote) is kept in hubllm.json next to the rules file, so the legacy entries are
// removed at the next start. Hubs that never issue scoped tokens keep the legacy route.
//
// Exception (agent-initiated calls outside a run: Telegram/Discord gateway, the agent's cron jobs,
// title generation): they use the default model in config.yaml. When that default (model.provider)
// points at a hub-key provider, exactly ONE legacy node-wide entry is kept for that default key only;
// every other legacy entry is removed. The hub limits what a legacy token can reach to the owner's
// default key plus currently running tasks (no finished tasks' pools). Task runs never use it: they
// use their own tk_ provider only.
type hubLLMState struct {
	mu     sync.Mutex
	path   string
	loaded bool
	Scoped bool     `json:"scoped"`
	Legacy []string `json:"legacy,omitempty"`
}

var hubLLMStates sync.Map // *Handler -> *hubLLMState

func (h *Handler) hubLegacy() *hubLLMState {
	if v, ok := hubLLMStates.Load(h); ok {
		return v.(*hubLLMState)
	}
	path := ""
	if h.RulesFile != "" {
		path = filepath.Join(filepath.Dir(h.RulesFile), "hubllm.json")
	}
	v, _ := hubLLMStates.LoadOrStore(h, &hubLLMState{path: path})
	return v.(*hubLLMState)
}

func (s *hubLLMState) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.path == "" {
		return
	}
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, s)
	}
}

func (s *hubLLMState) save() {
	if s.path == "" {
		return
	}
	if b, err := json.Marshal(s); err == nil {
		_ = os.WriteFile(s.path, b, 0o600)
	}
}

func (s *hubLLMState) addLegacy(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for _, x := range s.Legacy {
		if x == id {
			return
		}
	}
	s.Legacy = append(s.Legacy, id)
	s.save()
}

func (h *Handler) scopedHub() bool {
	s := h.hubLegacy()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	return s.Scoped
}

// noteScopedHub records that the hub issues scoped tokens and removes the legacy entry for id.
func (h *Handler) noteScopedHub(id string) {
	s := h.hubLegacy()
	s.mu.Lock()
	s.load()
	if !s.Scoped {
		s.Scoped = true
		s.save()
	}
	s.mu.Unlock()
	h.retireLegacy(id)
}

// isDefaultProvider reports whether config.yaml's default model (model.provider) is the provider
// entry of hub key id. known is false when config.yaml cannot be read or parsed.
func (h *Handler) isDefaultProvider(id string) (isDefault, known bool) {
	if h.Home == "" {
		return false, false
	}
	b, err := os.ReadFile(filepath.Join(h.Home, "config.yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return false, true
	}
	if err != nil {
		return false, false
	}
	var cfg struct {
		Model struct {
			Provider string `yaml:"provider"`
		} `yaml:"model"`
	}
	if yaml.Unmarshal(b, &cfg) != nil {
		return false, false
	}
	return strings.TrimPrefix(cfg.Model.Provider, "custom:") == vault.ProviderName(id), true
}

// retireLegacy deletes the node-wide hub provider entry for a hub-stored key id (never a vault key).
func (h *Handler) retireLegacy(id string) {
	if h.Store == nil || h.files() == nil || !h.usesHubProxy(id) {
		return
	}
	if isDef, known := h.isDefaultProvider(id); isDef || !known {
		return // the default model's one legacy entry stays (gateway/cron/title); unknown default: keep
	}
	// Once per key per process: every scoped run calls this, and a delete queues a spool job.
	if _, done := legacyRetired.LoadOrStore(hubProviderKey{h, id}, struct{}{}); done {
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
	defer cancel()
	if err := h.Store.Delete(ctx, id); err != nil {
		h.Log.Debug("could not remove the legacy hub model route", "secret_id", id, "error", err)
		return
	}
	hubProviders.Delete(hubProviderKey{h, id})
	s := h.hubLegacy()
	s.mu.Lock()
	s.load()
	keep := s.Legacy[:0]
	for _, x := range s.Legacy {
		if x != id {
			keep = append(keep, x)
		}
	}
	s.Legacy = keep
	s.save()
	s.mu.Unlock()
}

// removeLegacyHubProviders runs at start: once scoped tokens are known to work, every legacy
// node-wide hub provider entry this link wrote is deleted from config.yaml.
func (h *Handler) removeLegacyHubProviders() {
	s := h.hubLegacy()
	s.mu.Lock()
	s.load()
	scoped := s.Scoped
	ids := append([]string(nil), s.Legacy...)
	s.mu.Unlock()
	if !scoped {
		return
	}
	for _, id := range ids {
		h.retireLegacy(id)
	}
}

// ---- per-task scoped token and pool fallbacks ----

// taskProviderID is the id of the per-task hub provider entry. Its
// X-Synus-Secret-Id header carries this id; the hub reads it as "the key this
// task's token is scoped to" (a secret id outside the token's scope is refused).
// taskProviders records the per-task entries written by this process (hubProviderKey -> struct{}).
var taskProviders sync.Map

func taskProviderID(taskID string) string { return vault.TaskRouteIDPrefix + taskID }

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
	// Registered before the write so a concurrent sweep never removes an entry being created.
	taskProviders.Store(hubProviderKey{h, id}, struct{}{})
	if err := h.Store.PutModel(ctx, id, vault.HubProviderLabel, meta, d.LLMToken); err != nil {
		h.Log.Warn("could not set up the task model route", "task_id", d.TaskID, "error", err)
		return errors.New("could not set up the hub model route on this server")
	}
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

// poolFallbackOptions returns the run's own fallback chain as the request's model_options
// (sealed pool members only). It travels with the run (/v1/runs body) and the agent builds the
// run's agent with exactly this chain, so concurrent runs on one server never share or overwrite
// each other's chain. An empty list means "no managed fallbacks for this run".
func (h *Handler) poolFallbackOptions(d RunData) map[string]any {
	if h.Replay == nil {
		return nil
	}
	fb := fallbackProviders(d, func(id string) bool { return h.Replay.Kind(id) == envelope.KindModel })
	return map[string]any{"fallback_providers": nonNilFallbacks(fb)}
}

// clearSharedFallbacks removes the synus-managed entries older links wrote into the shared
// config.yaml chain (the chain is per run now). Best effort, once per link start.
func (h *Handler) clearSharedFallbacks() {
	if h.Store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
	defer cancel()
	if err := h.Store.ApplyConfig(ctx, PushConfigData{Fallbacks: []FallbackProvider{}, FallbacksOnly: true}); err != nil {
		h.Log.Debug("could not clear the shared fallback chain", "error", err)
	}
}

// ---- sweep of leftover per-task providers ----

const taskProviderSweepEvery = 10 * time.Minute

var sweepStarted sync.Map // *Handler -> struct{}

// liveTaskIDs are the tasks whose per-task provider entry must stay: running tasks and entries this
// process wrote (not yet dropped).
func (h *Handler) liveTaskIDs() []string {
	seen := map[string]bool{}
	h.mu.Lock()
	for id := range h.tasks {
		seen[id] = true
	}
	h.mu.Unlock()
	taskProviders.Range(func(k, _ any) bool {
		if hk, ok := k.(hubProviderKey); ok && hk.h == h {
			seen[strings.TrimPrefix(hk.id, "tk_")] = true
		}
		return true
	})
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	return ids
}

// sweepTaskProviders removes tk_ provider entries (each holds a scoped hub token) whose task is not
// running, e.g. left behind when synus-link crashed mid-run.
func (h *Handler) sweepTaskProviders() {
	if h.Store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 2*time.Minute)
	defer cancel()
	if err := h.Store.SweepTaskProviders(ctx, h.liveTaskIDs()); err != nil {
		h.Log.Warn("could not sweep leftover task model routes", "error", err)
	}
}

// startTaskProviderSweep sweeps now and then every taskProviderSweepEvery, once per Handler.
// Called after the saved runs were re-attached, so resumed tasks count as running.
func (h *Handler) startTaskProviderSweep() {
	if _, dup := sweepStarted.LoadOrStore(h, struct{}{}); dup {
		return
	}
	// The first pass runs inline: it rewrites config.yaml, and doing it in the background raced the
	// first agent_config/put_model jobs (and test cleanup) for the same files.
	h.removeLegacyHubProviders()
	h.clearSharedFallbacks()
	h.sweepTaskProviders()
	go func() {
		t := time.NewTicker(taskProviderSweepEvery)
		defer t.Stop()
		for {
			select {
			case <-h.base().Done():
				return
			case <-t.C:
				h.sweepTaskProviders()
			}
		}
	}()
}

func nonNilFallbacks(fb []FallbackProvider) []FallbackProvider {
	if fb == nil {
		return []FallbackProvider{}
	}
	return fb
}
