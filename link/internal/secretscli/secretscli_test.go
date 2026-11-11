package secretscli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/synus/link/internal/vault"
)

func seed(t *testing.T) string {
	home := t.TempDir()
	v := &vault.Vault{Home: home}
	if err := v.PutEnv("e1", "GitHub Main", vault.EnvMeta{SiteURL: "https://github.com"},
		vault.EnvCreds{Username: "octo", Password: "hunter2-secret", Extra: "totp"}); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestListNeverPrintsPasswords(t *testing.T) {
	home := seed(t)
	var out, errb bytes.Buffer
	if code := Main(home, []string{"list"}, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	s := out.String()
	if !strings.Contains(s, "GitHub Main") || !strings.Contains(s, "https://github.com") || !strings.Contains(s, "octo") {
		t.Fatal(s)
	}
	if strings.Contains(s, "hunter2") || strings.Contains(s, "totp") {
		t.Fatal("list leaked a secret value")
	}
}

func TestEnvironAndPrefix(t *testing.T) {
	home := seed(t)
	if EnvPrefix("GitHub Main") != "SYNUS_SECRET_GITHUB_MAIN" {
		t.Fatal(EnvPrefix("GitHub Main"))
	}
	env, err := Environ(home, "github main")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "SYNUS_SECRET_GITHUB_MAIN_PASSWORD=hunter2-secret") || !strings.Contains(joined, "SYNUS_SECRET_GITHUB_MAIN_USERNAME=octo") {
		t.Fatal(joined)
	}
	if _, err := Environ(home, "nope"); err == nil {
		t.Fatal("unknown label must error")
	}
}

func TestUsageErrors(t *testing.T) {
	home := seed(t)
	var out, errb bytes.Buffer
	if Main(home, nil, &out, &errb) != 2 || Main(home, []string{"run", "x"}, &out, &errb) == 0 || Main(home, []string{"bogus"}, &out, &errb) != 2 {
		t.Fatal("bad usage must fail")
	}
}
