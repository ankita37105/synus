package llm

import "testing"

func TestKnownModel(t *testing.T) {
	for m, want := range map[string]bool{
		"claude-opus-5.5": true, "apiclaw/claude-opus-5.5": true, "claude-3-5-sonnet-20241022": true,
		"claude-haiku-4-5": true, "gpt-5.5": true, "gpt-5.5-mini": true, "gpt-4o-mini": true, "gpt-4.1": true,
		"chatgpt-4o-latest": true, "o3": true, "o4-mini": true, "gemini-2.5-pro": true, "gemini-3-pro-preview": true,
		"qwen3-max": true, "qwen-turbo": true, "qwen3-coder-480b-a35b-instruct": true, "kimi-k3.1-pro": true,
		"kimi-k2-pro": true, "deepseek-chat": true, "deepseek-v3-pro": true, "deepseek-reasoner": true,
		"glm-4.6": true, "glm-4.5-air": true, "MiniMax-M3": true, "minimax-m2-highspeed": true,
		"gpt-6-sol": false, "sol-ultra-x": false, "model-a": false, "gpt-oss-120b": false, "claude": false,
		"text-embedding-3-large": false, "gpt-5-sol": false, "kimi-sol": false,
	} {
		if got := KnownModel(m); got != want {
			t.Errorf("KnownModel(%q) = %v, want %v", m, got, want)
		}
	}
}

func TestModelKey(t *testing.T) {
	for in, want := range map[string]string{
		"apiclaw/claude-opus-5.5": "claude-opus-5-5", "claude-opus-5-5": "claude-opus-5-5",
		"Claude_Opus_5.5": "claude-opus-5-5", "openrouter/x/gpt-5.5:free": "gpt-5-5", "MiniMax-M3": "minimax-m3",
	} {
		if got := ModelKey(in); got != want {
			t.Errorf("ModelKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickAutoRankFirst(t *testing.T) {
	c := []Candidate{NewCandidate("a", "", "claude-opus-5-5"), NewCandidate("b", "", "gpt-5.5-mini")}
	c[0].Rank, c[1].Rank = 1, 0
	if got := PickAuto(c, AutoRequest{Mode: "deep"}); got[0].Model != "gpt-5.5-mini" {
		t.Fatalf("rank ignored: %+v", got)
	}
}
