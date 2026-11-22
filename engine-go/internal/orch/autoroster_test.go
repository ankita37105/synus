package orch

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

func (e *env) autoKey(id, meta string, node string) {
	e.t.Helper()
	var sealed map[string]string
	if node != "" {
		sealed = map[string]string{node: "sealed"}
	}
	if _, err := e.st.CreateSecret(e.ctx, contracts.Secret{ID: id, UserID: e.user, Kind: "model", Label: id, Meta: json.RawMessage(meta)}, sealed); err != nil {
		e.t.Fatal(err)
	}
	if node != "" {
		if err := e.st.AckSecret(e.ctx, e.user, node, id, true, ""); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestAutoRosterTiers(t *testing.T) {
	for model, want := range map[string]string{
		"claude-opus-5-5":         TierStrong,
		"anthropic/claude-opus-4": TierStrong,
		"gpt-5.5":                 TierStrong,
		"o3":                      TierStrong,
		"gemini-2.5-pro":          TierStrong,
		"qwen3-max":               TierStrong,
		"kimi-k2-pro":             TierStrong,
		"deepseek-v3-pro":         TierStrong,
		"deepseek-reasoner":       TierStrong,
		"glm-4.6":                 TierStrong,
		"gemini-2.5-flash":        TierFast,
		"gpt-5.5-mini":            TierFast,
		"minimax-m2-highspeed":    TierFast,
		"claude-haiku-4-5":        TierFast,
		"claude-sonnet-4-5":       TierFast,
		"deepseek-chat":           TierCheap,
		"qwen-turbo":              TierCheap,
		"glm-4.5-air":             TierCheap,
		"gpt-5.5-nano":            TierCheap,
		"gemini-2.5-flash-lite":   TierCheap,
		"text-embedding-3-large":  "",
		"openai/whisper-1":        "",
	} {
		if got := AutoTier(model); got != want {
			t.Errorf("AutoTier(%q) = %q, want %q", model, got, want)
		}
	}
}

// A server with only its own sealed keys (no hub LLM proxy) still gets Auto:
// the main model and the roster come from the keys' metadata.
func TestAutoRosterNodeKeysOnly(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{noKey: true})
	e.autoKey("nk1", `{"provider":"anthropic","default_model":"claude-opus-5-5","models":["claude-haiku-4-5"]}`, n.ID)
	e.autoKey("nk2", `{"provider":"deepseek","default_model":"deepseek-chat"}`, n.ID)
	e.autoKey("hk1", `{"storage":"hub","provider":"openai","default_model":"gpt-5.5"}`, "") // no proxy: unused
	main, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, Req: llm.AutoRequest{Mode: "deep"}}, e.user, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if main != (wire.ModelSel{SecretID: "nk1", Model: "claude-opus-5-5"}) {
		t.Fatalf("main = %+v", main)
	}
	want := []wire.RunModel{
		{SecretID: "nk1", Model: "claude-opus-5-5", Tier: TierStrong, Label: "Claude Opus 5.5"},
		{SecretID: "nk1", Model: "claude-haiku-4-5", Tier: TierFast, Label: "Claude Haiku 4.5"},
		{SecretID: "nk2", Model: "deepseek-chat", Tier: TierCheap, Label: "Deepseek Chat"},
	}
	if len(roster) != len(want) {
		t.Fatalf("roster = %+v", roster)
	}
	for i := range want {
		if roster[i] != want[i] {
			t.Fatalf("roster[%d] = %+v, want %+v", i, roster[i], want[i])
		}
	}
	// With no model proven on tools yet, even a short chat keeps the key's
	// default model (the strongest family) as the main model.
	main, _, err = BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, Req: llm.AutoRequest{Text: "hi"}}, e.user, n.ID)
	if err != nil || main.Model != "claude-opus-5-5" {
		t.Fatalf("short chat main = %+v %v", main, err)
	}
}

// Hub keys and server keys mix; the roster spreads across vendors, dedupes the
// same model reachable with two keys, and stops at AutoRosterMax.
func TestAutoRosterMixedVendorsAndCap(t *testing.T) {
	e := newEnv(t)
	n := e.setCaps(e.node("a", nodeOpt{noKey: true}), wire.CapHubLLM)
	e.autoKey("nk1", `{"provider":"anthropic","default_model":"claude-opus-5-5"}`, n.ID)
	e.autoKey("hk1", `{"storage":"hub","provider":"openrouter"}`, "")
	src := func(context.Context, string) ([]llm.Candidate, error) {
		var cs []llm.Candidate
		for _, m := range []string{
			"anthropic/claude-opus-5-5", "anthropic/claude-opus-4-5", "openai/gpt-5.5", "google/gemini-3-pro",
			"qwen/qwen3-max", "openai/gpt-5.5-mini", "google/gemini-2.5-flash", "anthropic/claude-haiku-4-5",
			"deepseek/deepseek-chat", "qwen/qwen-turbo", "openai/gpt-5.5-nano", "openai/text-embedding-3",
		} {
			cs = append(cs, llm.NewCandidate("hk1", "openrouter", m))
		}
		return append(cs, llm.NewCandidate("ghost", "x", "gpt-5.5")), nil // unknown key: skipped
	}
	main, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: llm.AutoRequest{Mode: "deep"}}, e.user, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if main.SecretID != "nk1" || main.Model != "claude-opus-5-5" {
		t.Fatalf("main = %+v (the server's own key wins a tie)", main)
	}
	if len(roster) != AutoRosterMax {
		t.Fatalf("roster has %d models: %+v", len(roster), roster)
	}
	names := map[string]bool{}
	tiers := map[string]int{}
	vendors := map[string]bool{}
	for _, m := range roster {
		k := m.Model
		if i := len("anthropic/"); len(k) > i && k[:i] == "anthropic/" {
			k = k[i:]
		}
		if names[k] {
			t.Fatalf("duplicate model %q in %+v", k, roster)
		}
		names[k] = true
		tiers[m.Tier]++
		vendors[modelVendor(llm.Candidate{SecretID: m.SecretID, Model: m.Model})] = true
		if m.SecretID == "ghost" || AutoTier(m.Model) == "" {
			t.Fatalf("bad roster entry %+v", m)
		}
	}
	if tiers[TierStrong] == 0 || tiers[TierFast] == 0 || tiers[TierCheap] == 0 {
		t.Fatalf("tiers = %v", tiers)
	}
	if len(vendors) < 4 {
		t.Fatalf("vendors = %v, want variety", vendors)
	}
	if roster[0].SecretID != "nk1" || roster[0].Tier != TierStrong {
		t.Fatalf("roster[0] = %+v, want the main model", roster[0])
	}
	// The first pick of each tier prefers a vendor not used yet.
	if roster[1].Tier != TierFast || modelVendor(llm.Candidate{Model: roster[1].Model}) == "anthropic" {
		t.Fatalf("roster[1] = %+v", roster[1])
	}
}

// With scoped per-task tokens only the main hub key may serve helpers; keys
// sealed on the server stay in the roster.
func TestAutoRosterScoped(t *testing.T) {
	e := newEnv(t)
	n := e.setCaps(e.node("a", nodeOpt{noKey: true}), wire.CapHubLLM)
	e.autoKey("hk1", `{"storage":"hub","provider":"anthropic","default_model":"claude-opus-5-5"}`, "")
	e.autoKey("hk2", `{"storage":"hub","provider":"openai","default_model":"gpt-5.5-mini"}`, "")
	e.autoKey("nk1", `{"provider":"deepseek","default_model":"deepseek-chat"}`, n.ID)
	main, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, Scoped: true, Req: llm.AutoRequest{Mode: "deep"}}, e.user, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if main.SecretID != "hk1" {
		t.Fatalf("main = %+v", main)
	}
	got := map[string]bool{}
	for _, m := range roster {
		got[m.SecretID] = true
	}
	if got["hk2"] || !got["hk1"] || !got["nk1"] {
		t.Fatalf("scoped roster = %+v", roster)
	}
}

func TestAutoRosterNothingUsable(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{noKey: true})
	if _, _, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st}, e.user, n.ID); !errors.Is(err, ErrNoAutoModel) {
		t.Fatalf("no keys: %v", err)
	}
	e.autoKey("hk1", `{"storage":"hub","provider":"openai","default_model":"gpt-5.5"}`, "")
	if _, _, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st}, e.user, n.ID); !errors.Is(err, ErrNoAutoModel) {
		t.Fatalf("hub key without proxy: %v", err)
	}
	other := e.node("b", nodeOpt{}) // a key sealed on another server does not count
	_ = other
	if _, _, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st}, e.user, n.ID); !errors.Is(err, ErrNoAutoModel) {
		t.Fatalf("key on another server: %v", err)
	}
}

func TestAutoRosterOrchHook(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{}) // sealed key "model-a", no hub_llm
	pick, ok := e.o.autoRosterFor(e.ctx, ResolveIn{UserID: e.user, Model: "auto", Mode: "deep"}, n)
	if !ok || pick.secret.ID != "sec-a" || pick.model != "model-a" || len(pick.roster) != 1 {
		t.Fatalf("pick = %+v %v", pick, ok)
	}
	if _, ok := e.o.autoRosterFor(e.ctx, ResolveIn{UserID: e.user, Model: "model-a"}, n); ok {
		t.Fatal("a named model is not Auto")
	}
	if _, ok := e.o.autoRosterFor(e.ctx, ResolveIn{UserID: e.user, Model: "auto", SecretID: "sec-a"}, n); ok {
		t.Fatal("a named key is not Auto")
	}
}

// liveKeys mirrors the 2026-11-22 VPS setup: four custom OpenAI-compatible
// gateways, one without a default model that lists an exotic "gpt-6-sol",
// and listings with two spellings of the same model.
func liveKeys(e *env) (contracts.Node, AutoSource) {
	n := e.setCaps(e.node("a", nodeOpt{noKey: true}), wire.CapHubLLM)
	e.autoKey("apiclaw", `{"storage":"hub","provider":"openai","default_model":"claude-opus-5.5"}`, "")
	e.autoKey("kimitk", `{"storage":"hub","provider":"openai","default_model":"kimi-k3.1-pro"}`, "")
	e.autoKey("tripln", `{"storage":"hub","provider":"openai","default_model":"MiniMax-M3"}`, "")
	e.autoKey("inferai", `{"storage":"hub","provider":"openai"}`, "")
	src := func(context.Context, string) ([]llm.Candidate, error) {
		listed := map[string][]string{
			"apiclaw": {"claude-opus-5.5", "apiclaw/claude-opus-5.5", "claude-opus-5-5", "gpt-5.5", "apiclaw/gpt-5.5", "claude-haiku-4.5"},
			"kimitk":  {"kimi-k3.1-pro", "kimi-k3.1-mini"},
			"tripln":  {"MiniMax-M3", "MiniMax-M3-highspeed"},
			"inferai": {"gpt-6-sol", "sol-ultra-x", "gpt-5.5-mini", "gemini-3-pro"},
		}
		var cs []llm.Candidate
		for _, id := range []string{"inferai", "apiclaw", "kimitk", "tripln"} {
			for _, m := range listed[id] {
				cs = append(cs, llm.NewCandidate(id, "openai", m))
			}
		}
		return cs, nil
	}
	return n, src
}

func TestAutoRosterUnknownModelNeverChosenWithDefault(t *testing.T) {
	e := newEnv(t)
	n, src := liveKeys(e)
	for _, req := range []llm.AutoRequest{{Text: "hi"}, {Mode: "deep"}, {Text: "build me a website"}, {Mode: "fast"}} {
		main, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: req}, e.user, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		if main.SecretID != "apiclaw" || llm.ModelKey(main.Model) != "claude-opus-5-5" {
			t.Fatalf("req %+v: main = %+v, want apiclaw's default claude-opus-5.5", req, main)
		}
		for _, m := range roster {
			if m.Model == "gpt-6-sol" || m.Model == "sol-ultra-x" {
				t.Fatalf("req %+v: unknown model in roster %+v", req, roster)
			}
		}
	}
}

func TestAutoRosterDuplicateSpellingsCollapsed(t *testing.T) {
	e := newEnv(t)
	n, src := liveKeys(e)
	_, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: llm.AutoRequest{Mode: "deep"}}, e.user, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range roster {
		k := llm.ModelKey(m.Model)
		if seen[k] {
			t.Fatalf("two spellings of %q in roster %+v", k, roster)
		}
		seen[k] = true
	}
	for _, want := range []string{"claude-opus-5-5", "kimi-k3-1-pro", "minimax-m3"} {
		if !seen[want] {
			t.Fatalf("roster lacks %s: %+v", want, roster)
		}
	}
	if llm.ModelKey("apiclaw/claude-opus-5.5") != llm.ModelKey("claude-opus-5-5") {
		t.Fatal("ModelKey does not unify spellings")
	}
}

func TestAutoRosterProvenToolModelPreferred(t *testing.T) {
	e := newEnv(t)
	n, src := liveKeys(e)
	task := func(id, secret, model string, steps int) {
		t.Helper()
		if _, err := e.st.CreateTask(e.ctx, contracts.Task{ID: id, UserID: e.user, ThreadID: "th", NodeID: n.ID,
			Status: contracts.TaskDone, Model: model, ModelSecretID: secret, StepsDone: steps}); err != nil {
			t.Fatal(err)
		}
	}
	task("t1", "kimitk", "kimi-k3.1-pro", 4)
	task("t2", "inferai", "gpt-6-sol", 0) // replied with fake tool output: not proven
	for _, req := range []llm.AutoRequest{{Text: "hi"}, {Mode: "deep"}} {
		main, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: req}, e.user, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		if main != (wire.ModelSel{SecretID: "kimitk", Model: "kimi-k3.1-pro"}) {
			t.Fatalf("req %+v: main = %+v, want the proven kimi-k3.1-pro", req, main)
		}
		if len(roster) == 0 || roster[0].Model != "kimi-k3.1-pro" {
			t.Fatalf("roster = %+v", roster)
		}
	}
	// The orchestrator hook reads the same history from its store.
	pick, ok := e.o.autoRosterFor(e.ctx, ResolveIn{UserID: e.user, Model: "auto", Text: "hi"}, n)
	if !ok || pick.model != "kimi-k3.1-pro" {
		t.Fatalf("hook pick = %+v %v", pick.model, ok)
	}
}

// An unknown model is still used when it is all there is.
func TestAutoRosterUnknownModelOnlyAsLastResort(t *testing.T) {
	e := newEnv(t)
	n := e.setCaps(e.node("a", nodeOpt{noKey: true}), wire.CapHubLLM)
	e.autoKey("inferai", `{"storage":"hub","provider":"openai"}`, "")
	src := func(context.Context, string) ([]llm.Candidate, error) {
		return []llm.Candidate{llm.NewCandidate("inferai", "openai", "gpt-6-sol")}, nil
	}
	main, _, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: llm.AutoRequest{Mode: "deep"}}, e.user, n.ID)
	if err != nil || main.Model != "gpt-6-sol" {
		t.Fatalf("main = %+v %v", main, err)
	}
}

type toolMarkStore interface {
	MarkToolsUnreliable(ctx context.Context, userID, secretID, model, reason string) error
}

func (e *env) markTools(secret, model string) {
	e.t.Helper()
	if err := e.st.(toolMarkStore).MarkToolsUnreliable(e.ctx, e.user, secret, model, "provider_side_tools"); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) toolTask(id, node, secret, model string, steps int) {
	e.t.Helper()
	if _, err := e.st.CreateTask(e.ctx, contracts.Task{ID: id, UserID: e.user, ThreadID: "th", NodeID: node,
		Status: contracts.TaskDone, Model: model, ModelSecretID: secret, StepsDone: steps}); err != nil {
		e.t.Fatal(err)
	}
}

// A model marked as not making real tool calls stays out of the main pick and
// the roster even when it once ran a tool step; the other spelling of a marked
// id (claude-opus-5.5 vs claude-opus-5-5) stays eligible.
func TestAutoRosterUnreliableMarkExcludes(t *testing.T) {
	e := newEnv(t)
	n, src := liveKeys(e)
	e.toolTask("t1", n.ID, "inferai", "gpt-6-sol", 1) // one real delegate_task call
	e.toolTask("t2", n.ID, "apiclaw", "claude-opus-5.5", 3)
	e.markTools("inferai", "gpt-6-sol")
	e.markTools("apiclaw", "claude-opus-5-5")
	for _, req := range []llm.AutoRequest{{Text: "hi"}, {Mode: "deep"}, {Text: "build me a website"}} {
		main, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: req}, e.user, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		if main.Model == "gpt-6-sol" || main.Model == "claude-opus-5-5" {
			t.Fatalf("req %+v: marked main %+v", req, main)
		}
		has55 := false
		for _, m := range roster {
			if m.Model == "gpt-6-sol" || m.Model == "claude-opus-5-5" {
				t.Fatalf("req %+v: marked model in roster %+v", req, roster)
			}
			if m.Model == "claude-opus-5.5" && m.SecretID == "apiclaw" {
				has55 = true
			}
		}
		if !has55 {
			t.Fatalf("req %+v: roster lacks claude-opus-5.5: %+v", req, roster)
		}
	}
	// The orchestrator hook reads the marks from its own store too.
	pick, ok := e.o.autoRosterFor(e.ctx, ResolveIn{UserID: e.user, Model: "auto", Text: "hi"}, n)
	if !ok || pick.model == "gpt-6-sol" || pick.model == "claude-opus-5-5" {
		t.Fatalf("hook pick = %+v %v", pick.model, ok)
	}
	for _, m := range pick.roster {
		if m.Model == "gpt-6-sol" || m.Model == "claude-opus-5-5" {
			t.Fatalf("hook roster has marked model: %+v", pick.roster)
		}
	}
}

// Proven tool runs outnumbering the marks lift the exclusion.
func TestAutoRosterUnreliableOutweighedByProven(t *testing.T) {
	e := newEnv(t)
	n, src := liveKeys(e)
	e.toolTask("t1", n.ID, "inferai", "gpt-6-sol", 2)
	e.toolTask("t2", n.ID, "inferai", "gpt-6-sol", 5)
	e.markTools("inferai", "gpt-6-sol")
	_, roster, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: llm.AutoRequest{Mode: "deep"}}, e.user, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range roster {
		found = found || m.Model == "gpt-6-sol"
	}
	if !found {
		t.Fatalf("gpt-6-sol (2 proven > 1 mark) missing from roster %+v", roster)
	}
}

// A marked model is still used when nothing else exists.
func TestAutoRosterUnreliableOnlyModelFallback(t *testing.T) {
	e := newEnv(t)
	n := e.setCaps(e.node("a", nodeOpt{noKey: true}), wire.CapHubLLM)
	e.autoKey("inferai", `{"storage":"hub","provider":"openai","default_model":"gpt-6-sol"}`, "")
	e.markTools("inferai", "gpt-6-sol")
	src := func(context.Context, string) ([]llm.Candidate, error) {
		return []llm.Candidate{llm.NewCandidate("inferai", "openai", "gpt-6-sol")}, nil
	}
	main, _, err := BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, HubModels: src, Req: llm.AutoRequest{Text: "hi"}}, e.user, n.ID)
	if err != nil || main.Model != "gpt-6-sol" {
		t.Fatalf("main = %+v %v", main, err)
	}
}
