package envcfg

import "testing"

func TestGetPrefersSynusThenLegacy(t *testing.T) {
	t.Setenv("SYNUS_FOO", "")
	t.Setenv("NX_FOO", "")
	if got := Get("SYNUS_FOO"); got != "" {
		t.Fatalf("unset: got %q", got)
	}
	if got := GetDefault("SYNUS_FOO", "d"); got != "d" {
		t.Fatalf("default: got %q", got)
	}
	t.Setenv("NX_FOO", "old")
	if got := Get("SYNUS_FOO"); got != "old" {
		t.Fatalf("legacy fallback: got %q", got)
	}
	t.Setenv("SYNUS_FOO", "new")
	if got := Get("SYNUS_FOO"); got != "new" {
		t.Fatalf("new wins: got %q", got)
	}
}
