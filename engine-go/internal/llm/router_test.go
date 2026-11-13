package llm

import (
	"strings"
	"testing"
)

func TestAutoModelTier(t *testing.T) {
	cases := map[string]Tier{
		"claude-opus-4-1-20250805":  TierFrontier,
		"claude-opus-5":             TierFrontier,
		"claude-3-opus-20240229":    TierStrong,
		"claude-sonnet-5-5":         TierFrontier,
		"claude-sonnet-4-20250514":  TierStrong,
		"claude-3-5-haiku-latest":   TierFast,
		"gpt-5":                     TierFrontier,
		"gpt-5.5":                   TierFrontier,
		"gpt-6":                     TierFrontier,
		"gpt-5-mini":                TierFast,
		"gpt-5-nano":                TierTiny,
		"gpt-4o":                    TierStrong,
		"gpt-4o-mini":               TierFast,
		"gpt-oss-120b":              TierStrong,
		"o3":                        TierFrontier,
		"o3-pro":                    TierFrontier,
		"o4-mini":                   TierFast,
		"o1":                        TierStrong,
		"gemini-2.5-pro":            TierFrontier,
		"gemini-3-pro-preview":      TierFrontier,
		"gemini-1.5-pro":            TierStrong,
		"gemini-2.5-flash":          TierFast,
		"gemini-2.5-flash-lite":     TierTiny,
		"grok-4":                    TierFrontier,
		"grok-4-fast":               TierFast,
		"grok-3":                    TierStrong,
		"moonshotai/kimi-k2":        TierFrontier,
		"kimi-k3":                   TierFrontier,
		"qwen3-max":                 TierFrontier,
		"qwen-max":                  TierFrontier,
		"qwen-plus":                 TierStrong,
		"deepseek-r1":               TierFrontier,
		"deepseek-reasoner":         TierFrontier,
		"deepseek-v4":               TierFrontier,
		"deepseek-chat":             TierStrong,
		"deepseek/deepseek-v3:free": TierStrong,
		"llama-3.1-8b-instant":      TierTiny,
		"llama-3.3-70b-versatile":   TierStrong,
		"mistral-small-latest":      TierTiny,
		"mystery-model-x":           TierStrong,
		"text-embedding-3-large":    TierUnusable,
		"whisper-1":                 TierUnusable,
		"tts-1-hd":                  TierUnusable,
		"dall-e-3":                  TierUnusable,
		"gpt-image-1":               TierUnusable,
		"gpt-4o-realtime-preview":   TierUnusable,
		"omni-moderation-latest":    TierUnusable,
		"gemini-2.5-flash-image":    TierUnusable,
		"":                          TierUnusable,
	}
	for model, want := range cases {
		if got := ModelTier(model); got != want {
			t.Errorf("ModelTier(%q) = %v, want %v", model, got, want)
		}
	}
}

func TestAutoVisionCapable(t *testing.T) {
	yes := []string{"claude-sonnet-5-5", "claude-3-haiku-20240307", "gpt-4o", "gpt-4.1-mini", "gpt-5", "chatgpt-4o-latest",
		"o3", "o4-mini", "gemini-2.5-flash", "grok-4", "qwen2.5-vl-72b-instruct", "pixtral-large-latest", "llama-4-maverick", "grok-2-vision-1212"}
	no := []string{"gpt-3.5-turbo", "gpt-4", "o3-mini", "o1-mini", "deepseek-chat", "deepseek-r1", "gpt-oss-120b", "mystery-model", "text-embedding-3-small"}
	for _, m := range yes {
		if !VisionCapable(m) {
			t.Errorf("VisionCapable(%q) = false", m)
		}
	}
	for _, m := range no {
		if VisionCapable(m) {
			t.Errorf("VisionCapable(%q) = true", m)
		}
	}
}

func TestAutoComplex(t *testing.T) {
	complex := []AutoRequest{
		{Text: "landing page for lord jagannath"},
		{Text: "Build me a todo app"},
		{Text: "write a report on solar adoption"},
		{Text: "analyse this data"},
		{Text: "make slides for monday"},
		{Text: "hi", Mode: "deep"},
		{Text: "hi", Mode: "team"},
		{Text: strings.Repeat("word ", 90)},
		{Text: "why does this fail?\n```go\nx := 1\n```"},
	}
	for _, r := range complex {
		if !r.Complex() {
			t.Errorf("Complex(%q, %q) = false", r.Text, r.Mode)
		}
	}
	for _, s := range []string{"hi", "thanks!", "what's the capital of France?", "I'm happy today", "tell me a joke"} {
		if (AutoRequest{Text: s, Mode: "fast"}).Complex() {
			t.Errorf("Complex(%q) = true", s)
		}
	}
}

func models(c []Candidate) []string {
	out := make([]string, len(c))
	for i, x := range c {
		out[i] = x.Model
	}
	return out
}

func cands(pairs ...string) []Candidate {
	var out []Candidate
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, NewCandidate(pairs[i], "x", pairs[i+1]))
	}
	return out
}

func TestAutoPickComplexPrefersFrontier(t *testing.T) {
	cs := cands(
		"k1", "gpt-4o-mini", "k1", "gpt-5", "k1", "gpt-5.5", "k1", "text-embedding-3-small", "k1", "gpt-4o",
		"k2", "claude-3-5-haiku-latest", "k2", "claude-opus-4-1-20250805", "k2", "claude-opus-4-1",
	)
	got := models(PickAuto(cs, AutoRequest{Text: "build a landing page"}))
	want := []string{"gpt-5.5", "gpt-5", "claude-opus-4-1", "claude-opus-4-1-20250805", "gpt-4o", "gpt-4o-mini", "claude-3-5-haiku-latest"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestAutoPickChatPrefersFastNotTiny(t *testing.T) {
	cs := cands("k1", "gpt-5-nano", "k1", "gpt-5", "k1", "gpt-5-mini", "k2", "claude-sonnet-4")
	got := models(PickAuto(cs, AutoRequest{Text: "hi there", Mode: "fast"}))
	want := []string{"gpt-5-mini", "gpt-5", "claude-sonnet-4", "gpt-5-nano"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
	// No fast model: the best one answers, tiny last.
	got = models(PickAuto(cands("k1", "gpt-5-nano", "k1", "gpt-4o", "k2", "claude-opus-5"), AutoRequest{Text: "hi"}))
	if got[0] != "claude-opus-5" || got[len(got)-1] != "gpt-5-nano" {
		t.Fatalf("got %v", got)
	}
}

func TestAutoPickImagesNeedVision(t *testing.T) {
	cs := cands("k1", "deepseek-r1", "k1", "deepseek-chat", "k2", "gpt-4o-mini", "k2", "gpt-4o")
	got := models(PickAuto(cs, AutoRequest{Text: "what is in this photo?", Images: true}))
	if got[0] != "gpt-4o-mini" || got[1] != "gpt-4o" {
		t.Fatalf("chat with image: %v", got)
	}
	got = models(PickAuto(cs, AutoRequest{Text: "analyse this chart", Images: true}))
	if got[0] != "gpt-4o" || got[2] != "deepseek-r1" {
		t.Fatalf("complex with image: %v", got)
	}
}

func TestAutoPickDropsDuplicatesAndAuto(t *testing.T) {
	cs := cands("k1", "gpt-5", "k1", "gpt-5", "k1", "auto", "k1", " ", "k1", "whisper-1")
	if got := models(PickAuto(cs, AutoRequest{Text: "x"})); len(got) != 1 || got[0] != "gpt-5" {
		t.Fatalf("got %v", got)
	}
	if got := PickAuto(nil, AutoRequest{}); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestAutoFallbackChainPrefersOtherKeys(t *testing.T) {
	ordered := cands("k1", "a", "k1", "b", "k1", "c", "k2", "d", "k3", "e", "k2", "f")
	got := models(FallbackChain(ordered, 3))
	if strings.Join(got, ",") != "d,e,b" {
		t.Fatalf("got %v", got)
	}
	if got := FallbackChain(ordered[:1], 3); got != nil {
		t.Fatalf("got %v", got)
	}
	if got := models(FallbackChain(cands("k1", "a", "k1", "b", "k1", "c"), 5)); strings.Join(got, ",") != "b,c" {
		t.Fatalf("got %v", got)
	}
}
