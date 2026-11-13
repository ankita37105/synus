package hubkeys

import "testing"

func TestEndpoint(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "")
	b, s, err := Endpoint(Meta{Provider: "anthropic"})
	if err != nil || b != "https://api.anthropic.com/v1" || s != "anthropic_messages" {
		t.Fatalf("anthropic: %q %q %v", b, s, err)
	}
	b, s, err = Endpoint(Meta{Provider: "openai", BaseURL: "https://x.example/v1/"})
	if err != nil || b != "https://x.example/v1" || s != "openai_chat" {
		t.Fatalf("openai override: %q %q %v", b, s, err)
	}
	if _, _, err = Endpoint(Meta{Provider: "custom"}); err == nil {
		t.Fatal("custom without base_url must fail")
	}
	if _, _, err = Endpoint(Meta{Provider: "custom", BaseURL: "http://127.0.0.1:1/v1", APIStyle: "openai_chat"}); err == nil {
		t.Fatal("private base_url must fail without SYNUS_ALLOW_PRIVATE_HOSTS")
	}
	if _, _, err = Endpoint(Meta{Provider: "nope"}); err == nil {
		t.Fatal("unknown provider must fail")
	}
	if got := ModelOrDefault(Meta{Provider: "openai"}); got == "" {
		t.Fatal("provider fallback model missing")
	}
	if got := ModelOrDefault(Meta{Provider: "openai", DefaultModel: "m"}); got != "m" {
		t.Fatalf("default_model ignored: %q", got)
	}
}
