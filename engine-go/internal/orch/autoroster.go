package orch

// Auto model on server runs, round two (docs/autonomy-contract.md 1 and 4.3):
// the main model and the helpers' roster come from BOTH the user's hub-stored
// keys (reached through the hub LLM proxy) and the keys sealed on the target
// server itself (the hub only knows their metadata: default model and, when
// present, a models list). Parallel helpers are spread across tiers and
// vendors so they share the load between providers.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

// AutoRosterMax is the most models the helpers' Auto roster carries (the link
// keeps at most 8 too).
const AutoRosterMax = 8

// ErrNoAutoModel means none of the user's keys gives a usable model on the server.
var ErrNoAutoModel = errors.New("no model for auto on this server")

// AutoRosterStore is the part of the store BuildAutoRoster reads.
type AutoRosterStore interface {
	GetNode(ctx context.Context, userID, nodeID string) (contracts.Node, error)
	ListSecrets(ctx context.Context, userID string) ([]contracts.Secret, error)
	ModelSecretOnNode(ctx context.Context, userID, secretID, nodeID string) (bool, error)
}

// AutoRosterDeps are the inputs of BuildAutoRoster besides the user and node.
type AutoRosterDeps struct {
	Store AutoRosterStore
	// HubModels lists the models of the user's keys (GET /api/models order);
	// optional: without it (or when it fails) each key's default model is used.
	HubModels AutoSource
	// Scoped is set when runs get per-task scoped hub LLM tokens: a run may then
	// only use its own hub key, so other hub keys stay out of the roster
	// (server-sealed keys never need a hub token and stay in).
	Scoped bool
	// Req describes the message, for the main model's choice (llm.PickAuto).
	Req llm.AutoRequest
}

// BuildAutoRoster picks the main model and the helpers' roster (up to
// AutoRosterMax models tagged strong/fast/cheap, varied vendors first) for an
// Auto run of userID on nodeID. Hub-stored keys count only when the server can
// use the hub LLM proxy; keys sealed on the server count when it acked them.
// ErrNoAutoModel when nothing is usable.
func BuildAutoRoster(ctx context.Context, d AutoRosterDeps, userID, nodeID string) (wire.ModelSel, []wire.RunModel, error) {
	p, err := buildAutoPlan(ctx, d, userID, nodeID)
	if err != nil {
		return wire.ModelSel{}, nil, err
	}
	return wire.ModelSel{SecretID: p.secret.ID, Model: p.model}, p.roster, nil
}

// autoRosterFor is BuildAutoRoster in the orchestrator's terms (the shape of
// autoFor): ok=false when the request is not Auto, names a key, or nothing is
// usable on node.
func (o *Orch) autoRosterFor(ctx context.Context, in ResolveIn, node contracts.Node) (autoChoice, bool) {
	if !isAuto(in.Model) || in.SecretID != "" {
		return autoChoice{}, false
	}
	o.mu.Lock()
	src := o.autoSource
	o.mu.Unlock()
	d := AutoRosterDeps{Store: fixedNode{AutoRosterStore: o.st, node: node}, HubModels: src, Scoped: o.scope != nil,
		Req: llm.AutoRequest{Text: in.Text, Images: in.Images, Mode: in.Mode}}
	p, err := buildAutoPlan(ctx, d, in.UserID, node.ID)
	if err != nil {
		return autoChoice{}, false
	}
	return p, true
}

// fixedNode answers GetNode with the node the caller already loaded.
type fixedNode struct {
	AutoRosterStore
	node contracts.Node
}

func (f fixedNode) GetNode(ctx context.Context, userID, nodeID string) (contracts.Node, error) {
	if f.node.ID == nodeID {
		return f.node, nil
	}
	return f.AutoRosterStore.GetNode(ctx, userID, nodeID)
}

func buildAutoPlan(ctx context.Context, d AutoRosterDeps, userID, nodeID string) (autoChoice, error) {
	if d.Store == nil {
		return autoChoice{}, ErrNoAutoModel
	}
	node, err := d.Store.GetNode(ctx, userID, nodeID)
	if err != nil {
		return autoChoice{}, err
	}
	secs, err := d.Store.ListSecrets(ctx, userID)
	if err != nil {
		return autoChoice{}, err
	}
	proxy := canProxy(node)
	// usable model keys: server-sealed ones acked on this node, hub ones when proxied.
	usable := map[string]contracts.Secret{}
	var nodeKeys, hubKeys []contracts.Secret
	for _, s := range secs {
		if s.Kind != "model" {
			continue
		}
		if hubStored(s) {
			if proxy {
				usable[s.ID] = s
				hubKeys = append(hubKeys, s)
			}
			continue
		}
		on, err := d.Store.ModelSecretOnNode(ctx, userID, s.ID, nodeID)
		if err != nil {
			return autoChoice{}, err
		}
		if on {
			usable[s.ID] = s
			nodeKeys = append(nodeKeys, s)
		}
	}
	if len(usable) == 0 {
		return autoChoice{}, ErrNoAutoModel
	}
	// Candidates: the server's own keys first (no hub hop), then the hub keys.
	var listed []llm.Candidate
	if d.HubModels != nil {
		if cs, err := d.HubModels(ctx, userID); err == nil {
			listed = cs
		}
	}
	bySecret := map[string][]llm.Candidate{}
	for _, c := range listed {
		if _, ok := usable[c.SecretID]; ok {
			bySecret[c.SecretID] = append(bySecret[c.SecretID], c)
		}
	}
	var cands []llm.Candidate
	add := func(s contracts.Secret) {
		if cs := bySecret[s.ID]; len(cs) > 0 {
			cands = append(cands, cs...)
			return
		}
		prov := secretProvider(s)
		for _, m := range secretModels(s) {
			cands = append(cands, llm.NewCandidate(s.ID, prov, m))
		}
	}
	for _, s := range nodeKeys {
		add(s)
	}
	for _, s := range hubKeys {
		add(s)
	}
	ordered := llm.PickAuto(cands, d.Req)
	if len(ordered) == 0 {
		return autoChoice{}, ErrNoAutoModel
	}
	main := ordered[0]
	mainSec := usable[main.SecretID]
	allowed := func(c llm.Candidate) bool {
		s, ok := usable[c.SecretID]
		if !ok {
			return false
		}
		return !d.Scoped || !hubStored(s) || c.SecretID == mainSec.ID
	}
	return autoChoice{secret: mainSec, model: main.Model, roster: autoRoster(cands, main, allowed, AutoRosterMax)}, nil
}

// secretModels is a key's model list from its metadata: "models" (when the
// meta carries one) and the default model, deduped, default first.
func secretModels(s contracts.Secret) []string {
	var meta struct {
		DefaultModel string   `json:"default_model"`
		Models       []string `json:"models"`
	}
	_ = json.Unmarshal(s.Meta, &meta)
	var out []string
	seen := map[string]bool{}
	for _, m := range append([]string{meta.DefaultModel}, meta.Models...) {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] || len(out) >= 300 {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

func secretProvider(s contracts.Secret) string {
	var meta struct {
		Provider string `json:"provider"`
	}
	_ = json.Unmarshal(s.Meta, &meta)
	return strings.TrimSpace(meta.Provider)
}

// AutoTier is the roster tier of a model by name: "strong" (opus, gpt-5, o3+,
// gemini pro, qwen max, kimi, deepseek pro/reasoner, glm...), "fast" (flash,
// mini, highspeed, haiku, sonnet before 5), "cheap" (nano, lite, deepseek chat,
// qwen turbo, glm air...). "" for models that cannot chat.
func AutoTier(model string) string {
	t := llm.ModelTier(model)
	if t == llm.TierUnusable {
		return ""
	}
	toks := nameTokens(model)
	has := func(ws ...string) bool {
		for _, t := range toks {
			for _, w := range ws {
				if t == w {
					return true
				}
			}
		}
		return false
	}
	first := ""
	if len(toks) > 0 {
		first = toks[0]
	}
	switch {
	case t == llm.TierTiny || has("nano", "lite", "tiny", "micro", "small", "air"):
		return TierCheap
	case strings.HasPrefix(first, "qwen") && has("turbo"):
		return TierCheap
	case strings.HasPrefix(first, "deepseek"):
		if t == llm.TierFrontier || has("pro", "reasoner") {
			return TierStrong
		}
		if has("flash", "mini", "highspeed", "fast") {
			return TierFast
		}
		return TierCheap
	case has("flash", "mini", "highspeed", "haiku", "instant", "fast", "turbo"):
		return TierFast
	case has("sonnet") && t != llm.TierFrontier:
		return TierFast
	}
	return TierStrong
}

// nameTokens lowercases a model id without "vendor/" prefix and ":variant"
// suffix and splits it into alphanumeric words.
func nameTokens(model string) []string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if i := strings.Index(m, ":"); i >= 0 {
		m = m[:i]
	}
	return strings.FieldsFunc(m, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
}

// modelVendor is the model family's vendor ("anthropic", "openai", ...), so
// helpers spread across providers; falls back to the key's provider.
func modelVendor(c llm.Candidate) string {
	m := strings.ToLower(strings.TrimSpace(c.Model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	for _, v := range []struct{ prefix, vendor string }{
		{"claude", "anthropic"}, {"gpt", "openai"}, {"chatgpt", "openai"}, {"o1", "openai"}, {"o3", "openai"},
		{"o4", "openai"}, {"o5", "openai"}, {"gemini", "google"}, {"gemma", "google"}, {"qwen", "qwen"},
		{"qwq", "qwen"}, {"kimi", "moonshot"}, {"moonshot", "moonshot"}, {"deepseek", "deepseek"},
		{"glm", "zhipu"}, {"grok", "xai"}, {"llama", "meta"}, {"mistral", "mistral"}, {"codestral", "mistral"},
		{"minimax", "minimax"},
	} {
		if strings.HasPrefix(m, v.prefix) {
			return v.vendor
		}
	}
	if c.Provider != "" {
		return strings.ToLower(c.Provider)
	}
	return "key:" + c.SecretID
}

// autoRoster builds the helpers' roster: the main model plus, round-robin over
// strong -> fast -> cheap, the best remaining model of each tier preferring
// vendors and keys used least so far. One entry per model name.
func autoRoster(cands []llm.Candidate, main llm.Candidate, allowed func(llm.Candidate) bool, max int) []wire.RunModel {
	ordered := llm.PickAuto(cands, llm.AutoRequest{Mode: "deep"}) // frontier first
	tiers := []string{TierStrong, TierFast, TierCheap}
	byTier := map[string][]llm.Candidate{}
	for _, c := range ordered {
		if c.SecretID == main.SecretID && c.Model == main.Model {
			continue
		}
		if tier := AutoTier(c.Model); tier != "" && allowed(c) {
			byTier[tier] = append(byTier[tier], c)
		}
	}
	mainTier := AutoTier(main.Model)
	if mainTier == "" {
		mainTier = TierStrong
	}
	var out []wire.RunModel
	names := map[string]bool{}
	vendors := map[string]int{}
	keys := map[string]int{}
	taken := map[string]bool{}
	put := func(c llm.Candidate, tier string) {
		names[strings.Join(nameTokens(c.Model), "-")] = true
		vendors[modelVendor(c)]++
		keys[c.SecretID]++
		taken[c.SecretID+"\x00"+c.Model] = true
		out = append(out, wire.RunModel{SecretID: c.SecretID, Model: c.Model, Tier: tier, Label: ModelLabel(c.Model)})
	}
	mainPlaced := false
	for len(out) < max {
		progress := false
		for _, tier := range tiers {
			if len(out) >= max {
				break
			}
			if !mainPlaced && tier == mainTier {
				put(main, tier)
				mainPlaced, progress = true, true
				continue
			}
			best := -1
			for i, c := range byTier[tier] {
				if taken[c.SecretID+"\x00"+c.Model] || names[strings.Join(nameTokens(c.Model), "-")] {
					continue
				}
				if best < 0 {
					best = i
					continue
				}
				b := byTier[tier][best]
				if vc, vb := vendors[modelVendor(c)], vendors[modelVendor(b)]; vc != vb {
					if vc < vb {
						best = i
					}
					continue
				}
				if keys[c.SecretID] < keys[b.SecretID] {
					best = i
				}
			}
			if best >= 0 {
				put(byTier[tier][best], tier)
				progress = true
			}
		}
		if !progress {
			break
		}
	}
	return out
}
