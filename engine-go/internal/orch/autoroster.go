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
	"sort"
	"strings"
	"time"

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
	// ToolModels lists the (key id, model) pairs of the user's earlier tasks
	// that ran tool steps; optional: when nil, the Store's own ToolModels
	// method is used if it has one.
	ToolModels func(ctx context.Context, userID string) ([][2]string, error)
	// ToolCounts gives the number of tool-running tasks per exact (key id,
	// model); optional (the Store's ToolModelCounts when it has one).
	ToolCounts func(ctx context.Context, userID string) (map[[2]string]int, error)
	// Unreliable gives the user's "no real tool calls" marks per exact (key
	// id, model) seen since the given time; optional (the Store's
	// UnreliableToolModels when it has one).
	Unreliable func(ctx context.Context, userID string, since time.Time) (map[[2]string]int, error)
	// Cooling, optional, reports a (key, model) the hub skips right now; Auto
	// puts those last.
	Cooling AutoCooling

	// ordered / usable, when set, receive the ranked candidates and usable
	// keys (AutoFailover).
	ordered *[]llm.Candidate
	usable  *map[string]contracts.Secret
}

// UnreliableWindow is how long an "unreliable tools" mark keeps a model out of Auto.
const UnreliableWindow = 7 * 24 * time.Hour

// toolCountLister and unreliableLister are the optional store methods behind
// AutoRosterDeps.ToolCounts and AutoRosterDeps.Unreliable.
type toolCountLister interface {
	ToolModelCounts(ctx context.Context, userID string) (map[[2]string]int, error)
}

type unreliableLister interface {
	UnreliableToolModels(ctx context.Context, userID string, since time.Time) (map[[2]string]int, error)
}

// toolModelLister is the optional store method behind AutoRosterDeps.ToolModels.
type toolModelLister interface {
	ToolModels(ctx context.Context, userID string) ([][2]string, error)
}

// Trust ranks of Auto candidates (llm.Candidate.Rank), best first. A model
// that never drove a tool for this user can reply with made-up tool output
// instead of calling tools, so Auto trusts, in order: models proven to call
// tools here, each key's default model, well-known model families, and only
// when nothing else exists, unknown names.
const (
	rankProven  = 0
	rankDefault = 1
	rankKnown   = 2
	rankUnknown = 3
)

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
	if tl, ok := o.st.(toolModelLister); ok {
		d.ToolModels = tl.ToolModels
	}
	if tc, ok := o.st.(toolCountLister); ok {
		d.ToolCounts = tc.ToolModelCounts
	}
	if ul, ok := o.st.(unreliableLister); ok {
		d.Unreliable = ul.UnreliableToolModels
	}
	d.Cooling = o.autoCoolingFn()
	p, err := buildAutoPlan(ctx, d, in.UserID, node.ID)
	if err != nil {
		return autoChoice{}, false
	}
	return p, true
}

// AutoCooling reports whether the hub is skipping a (key, model) right now:
// rate limited, failing, or the key's plan quota used up.
type AutoCooling func(secretID, model string) bool

// SetAutoCooling sets the health check Auto uses to put skipped models last.
func (o *Orch) SetAutoCooling(f AutoCooling) {
	o.mu.Lock()
	o.autoCooling = f
	o.mu.Unlock()
}

func (o *Orch) autoCoolingFn() AutoCooling {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.autoCooling
}

// AutoFailover lists, best first, the hub-stored (key, model) pairs an Auto
// run of userID on nodeID may move to when its model is rate limited or its
// key's quota is used up: the Auto pick's own trust ranking (models proven
// to call tools, key defaults, known families; never models marked as faking
// tool calls), healthy ones first. Keys sealed on the server are left out:
// only the hub proxy calls this. Nil when nothing is usable.
func (o *Orch) AutoFailover(ctx context.Context, userID, nodeID, text string) []llm.Candidate {
	node, err := o.st.GetNode(ctx, userID, nodeID)
	if err != nil {
		return nil
	}
	o.mu.Lock()
	src := o.autoSource
	o.mu.Unlock()
	var ordered []llm.Candidate
	usable := map[string]contracts.Secret{}
	d := AutoRosterDeps{Store: fixedNode{AutoRosterStore: o.st, node: node}, HubModels: src,
		Req: llm.AutoRequest{Text: text}, Cooling: o.autoCoolingFn(), ordered: &ordered, usable: &usable}
	if tl, ok := o.st.(toolModelLister); ok {
		d.ToolModels = tl.ToolModels
	}
	if tc, ok := o.st.(toolCountLister); ok {
		d.ToolCounts = tc.ToolModelCounts
	}
	if ul, ok := o.st.(unreliableLister); ok {
		d.Unreliable = ul.UnreliableToolModels
	}
	if _, err := buildAutoPlan(ctx, d, userID, nodeID); err != nil {
		return nil
	}
	out := ordered[:0:0]
	for _, c := range ordered {
		if s, ok := usable[c.SecretID]; ok && hubStored(s) {
			out = append(out, c)
		}
	}
	return out
}

// coolingLast moves the candidates cooling reports behind the others,
// keeping the order otherwise (nil cooling: unchanged).
func coolingLast(cands []llm.Candidate, cooling AutoCooling) []llm.Candidate {
	if cooling == nil || len(cands) == 0 {
		return cands
	}
	out := make([]llm.Candidate, 0, len(cands))
	var cool []llm.Candidate
	for _, c := range cands {
		if cooling(c.SecretID, c.Model) {
			cool = append(cool, c)
		} else {
			out = append(out, c)
		}
	}
	return append(out, cool...)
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
	cands = rankCandidates(ctx, d, userID, usable, cands)
	req := d.Req
	if len(cands) > 0 && cands[0].Rank == rankDefault {
		// No proven model: the main model is the default model of the key with
		// the strongest family, whatever the message.
		req.Mode = "deep"
	}
	// Models the hub is skipping right now (rate limited, or the key's plan
	// quota used up) go last, for the main pick and the helpers' roster alike:
	// a mission cycle must not re-pick the key that just failed.
	cands = coolingLast(cands, d.Cooling)
	ordered := coolingLast(llm.PickAuto(cands, req), d.Cooling)
	if len(ordered) == 0 {
		return autoChoice{}, ErrNoAutoModel
	}
	if d.ordered != nil {
		*d.ordered = ordered
		*d.usable = usable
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
	if d.Cooling != nil && !d.Cooling(main.SecretID, main.Model) {
		// The main model works: helpers stay off models the hub is skipping.
		base := allowed
		allowed = func(c llm.Candidate) bool { return base(c) && !d.Cooling(c.SecretID, c.Model) }
	}
	return autoChoice{secret: mainSec, model: main.Model, roster: autoRoster(cands, main, allowed, AutoRosterMax)}, nil
}

// rankCandidates sets each candidate's trust rank (rankProven...), drops
// models marked as not making real tool calls (see unreliableMarks) and unknown
// model names while anything better exists. The result is sorted by rank
// (stable).
func rankCandidates(ctx context.Context, d AutoRosterDeps, userID string, usable map[string]contracts.Secret, cands []llm.Candidate) []llm.Candidate {
	tools := d.ToolModels
	if tools == nil {
		if tl, ok := d.Store.(toolModelLister); ok {
			tools = tl.ToolModels
		}
	}
	proven := map[string]bool{}    // key id + model key
	provenAny := map[string]bool{} // model key, tasks without a key id
	if tools != nil {
		if ps, err := tools(ctx, userID); err == nil {
			for _, p := range ps {
				if p[0] == "" {
					provenAny[llm.ModelKey(p[1])] = true
				} else {
					proven[p[0]+"\x00"+llm.ModelKey(p[1])] = true
				}
			}
		}
	}
	marked := unreliableMarks(ctx, d, userID)
	defaults := map[string]string{}
	for id, s := range usable {
		if def := secretDefault(s); def != "" {
			defaults[id] = llm.ModelKey(def)
		}
	}
	// Marked models stay out unless nothing else can chat.
	cleanExists := false
	for _, c := range cands {
		if !marked(c) && llm.ModelTier(c.Model) != llm.TierUnusable {
			cleanExists = true
			break
		}
	}
	if cleanExists {
		kept := cands[:0:0]
		for _, c := range cands {
			if !marked(c) {
				kept = append(kept, c)
			}
		}
		cands = kept
	}
	best := rankUnknown
	for i := range cands {
		k := llm.ModelKey(cands[i].Model)
		switch {
		case proven[cands[i].SecretID+"\x00"+k] || provenAny[k]:
			cands[i].Rank = rankProven
		case defaults[cands[i].SecretID] == k:
			cands[i].Rank = rankDefault
		case llm.KnownModel(cands[i].Model):
			cands[i].Rank = rankKnown
		default:
			cands[i].Rank = rankUnknown
		}
		if cands[i].Rank < best && llm.ModelTier(cands[i].Model) != llm.TierUnusable {
			best = cands[i].Rank
		}
	}
	out := cands[:0:0]
	for _, c := range cands {
		if c.Rank < rankUnknown || best == rankUnknown {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Rank < out[j].Rank })
	return out
}

// unreliableMarks returns whether a candidate is marked as not making real
// tool calls for this user: it has marks (exact key id and EXACT model id, or
// a key-less mark of that exact id) seen within UnreliableWindow, and its
// proven tool-task count for that exact id does not exceed them. Model ids are
// not normalised here: two spellings can behave differently at one gateway.
func unreliableMarks(ctx context.Context, d AutoRosterDeps, userID string) func(llm.Candidate) bool {
	none := func(llm.Candidate) bool { return false }
	ul := d.Unreliable
	if ul == nil {
		if x, ok := d.Store.(unreliableLister); ok {
			ul = x.UnreliableToolModels
		}
	}
	if ul == nil {
		return none
	}
	marks, err := ul(ctx, userID, time.Now().Add(-UnreliableWindow))
	if err != nil || len(marks) == 0 {
		return none
	}
	tc := d.ToolCounts
	if tc == nil {
		if x, ok := d.Store.(toolCountLister); ok {
			tc = x.ToolModelCounts
		}
	}
	var counts map[[2]string]int
	if tc != nil {
		counts, _ = tc(ctx, userID)
	}
	return func(c llm.Candidate) bool {
		m := strings.TrimSpace(c.Model)
		u := marks[[2]string{c.SecretID, m}] + marks[[2]string{"", m}]
		if u == 0 {
			return false
		}
		p := counts[[2]string{c.SecretID, m}] + counts[[2]string{"", m}]
		return p <= u
	}
}

// secretDefault is the key's default model from its metadata ("" when none).
func secretDefault(s contracts.Secret) string {
	var meta struct {
		DefaultModel string `json:"default_model"`
	}
	_ = json.Unmarshal(s.Meta, &meta)
	return strings.TrimSpace(meta.DefaultModel)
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
	names := map[string]bool{llm.ModelKey(main.Model): true} // one spelling per model
	vendors := map[string]int{}
	keys := map[string]int{}
	taken := map[string]bool{}
	put := func(c llm.Candidate, tier string) {
		names[llm.ModelKey(c.Model)] = true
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
				if taken[c.SecretID+"\x00"+c.Model] || names[llm.ModelKey(c.Model)] {
					continue
				}
				if best < 0 {
					best = i
					continue
				}
				b := byTier[tier][best]
				if c.Rank != b.Rank { // proven, then default, then known models
					if c.Rank < b.Rank {
						best = i
					}
					continue
				}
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
