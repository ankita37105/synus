package vault

import (
	"os"
	"path/filepath"
	"testing"
)

const fallbackBefore = `model:
  provider: custom:synus-6b31
  default: m1
providers:
  synus-6b31:
    api: https://example.test/v1
    key_env: SYNUS_KEY_6B31
# user's own chain entry
fallback_providers:
  - provider: openrouter
    model: some/model
`

func TestSetFallbackProvidersGolden(t *testing.T) {
	home := t.TempDir()
	v := &Vault{Home: home}
	if err := os.WriteFile(v.ConfigFile(), []byte(fallbackBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.SetFallbackProviders([]FallbackProvider{
		{Provider: ProviderRef("sealed-1"), Model: "gpt-4o"},
		{Provider: ProviderRef("sealed-2"), Model: "claude-sonnet-5-5"},
		{Provider: ProviderRef("sealed-2"), Model: "claude-sonnet-5-5"}, // duplicate
		{Provider: "openrouter", Model: "ignored"},                      // not synus-managed
		{Provider: ProviderRef("sealed-3"), Model: ""},                  // no model
	}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(v.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "fallback_golden.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("config.yaml mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	// Replacing with another set swaps only the managed entries.
	if err := v.SetFallbackProviders([]FallbackProvider{{Provider: ProviderRef("sealed-9"), Model: "m9"}}); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(v.ConfigFile())
	if !contains2(string(got), "some/model") || !contains2(string(got), "m9") || contains2(string(got), "gpt-4o") {
		t.Fatalf("replace failed:\n%s", got)
	}
	// Clearing removes managed entries but keeps the user's.
	if err := v.SetFallbackProviders(nil); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(v.ConfigFile())
	if !contains2(string(got), "some/model") || contains2(string(got), "m9") {
		t.Fatalf("clear failed:\n%s", got)
	}
}

func TestSetFallbackProvidersNoFileNoop(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	if err := v.SetFallbackProviders(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.ConfigFile()); !os.IsNotExist(err) {
		t.Fatalf("config.yaml was created for an empty chain: %v", err)
	}
}

func contains2(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
