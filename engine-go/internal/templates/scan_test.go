package templates

import (
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func base() Manifest {
	return Manifest{
		Format:       contracts.TemplateFormat,
		Name:         "Helper",
		Look:         Look{Shape: "orb", Color: 2},
		Instructions: "You help with the inbox. Ask before sending anything.",
	}
}

// Every one of these must make an export fail (hard finding) and be gone
// from the cleaned text.
func TestScanHardSecrets(t *testing.T) {
	cases := map[string]string{
		"openai":       "Use the key sk-proj-AbCdEfGh1234567890abcdEFGH for calls.",
		"anthropic":    "key: sk-ant-api03-ZZZZZZZZZZZZZZZZZZZZ1234",
		"github":       "Token ghp_0123456789abcdefghijABCDEFGHIJ012345",
		"github pat":   "github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz",
		"aws":          "AWS AKIAIOSFODNN7EXAMPLE is the account",
		"google":       "maps AIzaSyA1234567890abcdefghijklmnopqrstu",
		"slack":        "bot xoxb-1234567890-0987654321-AbCdEfGhIjKl",
		"stripe":       "charge with sk_live_51Habcdefghijklmnop",
		"jwt":          "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"private key":  "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----",
		"slack hook":   "Post to https://hooks.slack.com/services/T000/B000/XXXXXXXXXXXXXXXX when done",
		"discord hook": "https://discord.com/api/webhooks/123456/abcdefABCDEF",
		"synus hook":   "Trigger https://synus.example.com/hooks/9f8e7d6c5b4a39281706f5e4d3c2b1a0",
		"url password": "Connect to postgres://admin:hunter22@db.internal:5432/app",
		"url token":    "Fetch https://api.example.com/v1/data?api_key=abc123def456 daily",
		"password kv":  "The admin password: hunter2024!",
		"api key kv":   `api_key = "q8w7e6r5t4y3u2i1"`,
		"random token": "Use 9fA3kQ7zLm2Xc8Vb4Nn6Pq1Rs5Tu0Wy3Ze7Hd for auth",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			m := base()
			m.Instructions = "Do the work.\n" + text
			fs := Scan(&m, ScanOptions{})
			if !HasHard(fs) {
				t.Fatalf("no hard finding for %q (findings %+v)", text, fs)
			}
			if !strings.Contains(m.Instructions, "removed]") {
				t.Fatalf("not redacted: %q", m.Instructions)
			}
		})
	}
}

func TestScanSecretInMemoryAndRoutine(t *testing.T) {
	m := base()
	m.Memories = []Memory{{Kind: "fact", Text: "The deploy token is ghp_0123456789abcdefghijABCDEFGHIJ012345"}, {Kind: "preference", Text: "Short answers."}}
	m.Routines = []Routine{{Name: "Ping", Prompt: "Call https://hooks.slack.com/services/T0/B0/abcdef", Cron: "0 9 * * *"}}
	fs := Scan(&m, ScanOptions{})
	if !HasHard(fs) {
		t.Fatal("want hard findings")
	}
	if len(m.Memories) != 1 || m.Memories[0].Text != "Short answers." {
		t.Fatalf("secret memory kept: %+v", m.Memories)
	}
	if strings.Contains(m.Routines[0].Prompt, "hooks.slack.com") {
		t.Fatal("routine prompt not redacted")
	}
	fields := map[string]bool{}
	for _, f := range fs {
		fields[f.Field] = true
	}
	if !fields["memories[0]"] || !fields["routines[0].prompt"] {
		t.Fatalf("fields %v", fields)
	}
}

func TestScanPersonalData(t *testing.T) {
	m := base()
	m.Instructions = "Forward urgent mail to ann.lee@example.com or call +1 415 555 0100. " +
		"Use {{vault:Shop API.value}} for the shop. Deploy on 203.0.113.7 (server n_7f3a9c2e1b) or prod-box-1."
	m.Memories = []Memory{
		{Kind: "fact", Text: "Ann's email is ann@example.org."},
		{Kind: "fact", Text: "Her phone is (415) 555-0199."},
		{Kind: "preference", Text: "Bullet lists over paragraphs."},
	}
	fs := Scan(&m, ScanOptions{ServerIDs: []string{"n_7f3a9c2e1b"}, ServerNames: []string{"prod-box-1"}})
	if HasHard(fs) {
		t.Fatalf("personal data must not be hard: %+v", fs)
	}
	for _, bad := range []string{"ann.lee@example.com", "555 0100", "{{vault", "203.0.113.7", "n_7f3a9c2e1b", "prod-box-1"} {
		if strings.Contains(m.Instructions, bad) {
			t.Errorf("instructions still contain %q: %s", bad, m.Instructions)
		}
	}
	if len(m.Memories) != 1 || m.Memories[0].Text != "Bullet lists over paragraphs." {
		t.Fatalf("personal memories kept: %+v", m.Memories)
	}
	reasons := map[string]bool{}
	for _, f := range fs {
		reasons[f.Reason] = true
	}
	for _, want := range []string{"email address", "phone number", "vault reference", "IP address", "server id", "server name"} {
		if !reasons[want] {
			t.Errorf("missing finding %q in %+v", want, fs)
		}
	}
}

// Ordinary job descriptions must pass untouched.
func TestScanNoFalsePositives(t *testing.T) {
	texts := []string{
		"You triage the inbox every weekday at 9:00. Password resets go to the IT queue; a token of thanks is fine.",
		"Never share a secret. The password: required field on forms must be filled by the user.",
		"Release notes live at https://github.com/example/project/releases and the changelog-for-version-2-and-later page.",
		"Track 2026-11-24 deadlines, budgets like 12,500.00 and version 1.24.3; cron 0 8 * * 1-5.",
		"Summarise in 3 bullets. Use the docs-auditor-checklist-for-public-repositories skill.",
		"Commit messages follow type(scope): summary. Ask before posting anywhere.",
	}
	for _, s := range texts {
		m := base()
		m.Instructions = s
		if fs := Scan(&m, ScanOptions{}); len(fs) != 0 {
			t.Errorf("false positive on %q: %+v", s, fs)
		}
		if m.Instructions != s {
			t.Errorf("text changed: %q -> %q", s, m.Instructions)
		}
	}
}
