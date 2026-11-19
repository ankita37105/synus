package link

import "testing"

func TestWithModeOptions(t *testing.T) {
	base := map[string]any{"fallback_providers": []any{}}
	if got := withModeOptions("fast", base); got["reasoning"] != nil || len(got) != 1 {
		t.Fatalf("fast: %v", got)
	}
	got := withModeOptions("deep", base)
	r, _ := got["reasoning"].(map[string]any)
	if r["effort"] != "high" || r["enabled"] != true || got["fallback_providers"] == nil {
		t.Fatalf("deep: %v", got)
	}
	if base["reasoning"] != nil {
		t.Fatal("input map was modified")
	}
	if withModeOptions("deep", nil)["reasoning"] == nil {
		t.Fatal("nil options")
	}
}
