package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestAccountSensitiveEndpointsNeedPassword(t *testing.T) {
	p := newPVH(t, true)
	tok := p.session()
	p.want(p.call(tok, "POST", "/api/account/email/set", map[string]any{}), http.StatusForbidden, "invalid_password")
	p.want(p.call(tok, "POST", "/api/account/email/set", map[string]any{"password": "wrong"}), http.StatusForbidden, "invalid_password")
	p.want(p.call(tok, "POST", "/api/account/2fa/totp/begin", map[string]any{}), http.StatusForbidden, "invalid_password")
	p.want(p.call(tok, "POST", "/api/account/passkeys/register/begin", map[string]any{"name": "k"}), http.StatusForbidden, "invalid_password")
	p.want(p.call(tok, "DELETE", "/api/account/passkeys/nope", map[string]any{"password": "wrong"}), http.StatusForbidden, "invalid_password")
}

func TestClampMaxTokens(t *testing.T) {
	in := `{"model":"m","max_tokens":999999,"max_completion_tokens":100}`
	out := string(clampMaxTokens([]byte(in)))
	if !strings.Contains(out, `"max_tokens":32000`) || !strings.Contains(out, `"max_completion_tokens":100`) {
		t.Fatalf("clamp: %s", out)
	}
	for _, same := range []string{`{"model":"m"}`, `{"max_tokens":500}`, `not json`} {
		if got := string(clampMaxTokens([]byte(same))); got != same {
			t.Fatalf("changed %q -> %q", same, got)
		}
	}
}
