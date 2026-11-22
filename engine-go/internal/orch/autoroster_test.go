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
	// A short chat picks a fast main model.
	main, _, err = BuildAutoRoster(e.ctx, AutoRosterDeps{Store: e.st, Req: llm.AutoRequest{Text: "hi"}}, e.user, n.ID)
	if err != nil || main.Model != "claude-haiku-4-5" {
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
