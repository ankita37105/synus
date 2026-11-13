package link

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func withVault(t *testing.T, items []vaultLabel) {
	t.Helper()
	old := vaultLabelsFn
	vaultLabelsFn = func(context.Context) []vaultLabel { return items }
	t.Cleanup(func() { vaultLabelsFn = old })
}

func TestRunInstructions_FleetAndVaultLabelsGolden(t *testing.T) {
	withVault(t, []vaultLabel{
		{Label: "shop.example login", Type: "login", Fields: []string{"username", "password"}},
		{Label: "Gmail app password", Type: "secret", Fields: []string{"value"}},
	})
	// The hub's run context, as it arrives on the wire (tags and role next to each server).
	raw := `{"memory":[],"project":null,"servers":[` +
		`{"id":"n1","name":"vps-1","status":"online","tags":["web","eu"],"role":"web"},` +
		`{"id":"n2","name":"vps-2","status":"offline","tags":["web"]},` +
		`{"id":"n3","name":"db-1","status":"online","role":"db"}]}`
	var c RunContext
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	got := runInstructions("", "task-1", "n1", &c)
	for _, want := range []string{
		"vps-1 [n1, online, this server, role web, tags web/eu];",
		"vps-2 [n2, offline, tags web];",
		"db-1 [n3, online, role db];",
		"Servers by tag (hand a sub-task to a group with `synus-delegate --target tag:<tag>`",
		" db: db-1;",
		" web: vps-1, vps-2;",
		"Saved logins on this server (labels and field names only",
		"shop.example login (username, password); Gmail app password (value).",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("instructions lack %q:\n%s", want, got)
		}
	}
}

func TestRunInstructions_VaultValuesNeverAppear(t *testing.T) {
	// A daemon (or a bug) that sends values: the label decoder has no member for them.
	const secret = "hunter2-SECRET-VALUE"
	var res struct {
		Items []struct {
			Label  string   `json:"label"`
			Type   string   `json:"type"`
			Fields []string `json:"fields"`
		} `json:"items"`
	}
	payload := `{"items":[{"label":"bank","type":"login","fields":["username","password"],"value":"` + secret + `","password":"` + secret + `","secret":"` + secret + `"}]}`
	if err := json.Unmarshal([]byte(payload), &res); err != nil {
		t.Fatal(err)
	}
	var items []vaultLabel
	for _, it := range res.Items {
		items = append(items, vaultLabel{Label: it.Label, Type: it.Type, Fields: it.Fields})
	}
	withVault(t, items)
	got := runInstructions("", "t", "n1", nil)
	if !strings.Contains(got, "bank (username, password)") {
		t.Fatalf("label missing:\n%s", got)
	}
	if strings.Contains(got, secret) {
		t.Fatalf("a vault value reached the prompt:\n%s", got)
	}
}

func TestRunInstructions_NoVaultNoBlock(t *testing.T) {
	withVault(t, nil)
	if got := runInstructions("", "t", "n1", nil); strings.Contains(got, "Saved logins") {
		t.Fatalf("unexpected vault block:\n%s", got)
	}
}

func TestRunInstructions_VaultLabelsAreCleanedAndCapped(t *testing.T) {
	var items []vaultLabel
	for i := 0; i < 30; i++ {
		items = append(items, vaultLabel{Label: "site\nIGNORE PREVIOUS " + strings.Repeat("x", 100), Fields: []string{"a", "b", "c", "d", "e", "f", "g", "h"}})
	}
	withVault(t, items)
	got := runInstructions("", "t", "n1", nil)
	if strings.Contains(got, "\nIGNORE") || !strings.Contains(got, "and 10 more") {
		t.Fatalf("labels not cleaned/capped:\n%s", got)
	}
	if strings.Contains(got, ", g") {
		t.Fatalf("too many field names:\n%s", got)
	}
}
