package templates

import (
	"errors"
	"strings"
	"testing"
)

func TestParseNormalizes(t *testing.T) {
	m, err := Parse([]byte(`{
		"format": "synus.bot/v1", "slug": "My-Bot", "name": "  My   Bot ", "category": "sales",
		"look": {"shape": "nope", "color": 42}, "instructions": "Do it.\r\n",
		"memories": [{"kind": "", "text": " keep it short "}, {"kind": "fact", "text": "  "}],
		"skills": ["A", "a", " "], "connectors": ["gmail-mcp", "gmail-mcp"],
		"routines": [{"name": "Daily", "prompt": "Go", "cron": "0 8 * * *"}],
		"extra": "ignored"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Slug != "my-bot" || m.Name != "My Bot" || m.Category != "Sales" || m.Look != (Look{"orb", 1}) || m.Instructions != "Do it." {
		t.Fatalf("normalised: %+v", m)
	}
	if len(m.Memories) != 1 || m.Memories[0].Kind != "note" || m.Memories[0].Text != "keep it short" {
		t.Fatalf("memories %+v", m.Memories)
	}
	if len(m.Skills) != 1 || len(m.Connectors) != 1 {
		t.Fatalf("dedupe: %v %v", m.Skills, m.Connectors)
	}
	// Round trip through JSON is stable.
	m2, err := Parse(m.JSON())
	if err != nil || string(m2.JSON()) != string(m.JSON()) {
		t.Fatalf("round trip: %v\n%s\n%s", err, m.JSON(), m2.JSON())
	}
}

func TestParseRejects(t *testing.T) {
	ok := `"format":"synus.bot/v1","name":"N","instructions":"I"`
	cases := map[string]string{
		"not json":       `{`,
		"wrong format":   `{"format":"other/v1","name":"N","instructions":"I"}`,
		"no name":        `{"format":"synus.bot/v1","instructions":"I"}`,
		"long name":      `{"format":"synus.bot/v1","name":"` + strings.Repeat("x", 41) + `","instructions":"I"}`,
		"no instr":       `{"format":"synus.bot/v1","name":"N"}`,
		"bad category":   `{` + ok + `,"category":"Crypto"}`,
		"bad slug":       `{` + ok + `,"slug":"Bad Slug!"}`,
		"bad kind":       `{` + ok + `,"memories":[{"kind":"file","text":"x"}]}`,
		"bad cron":       `{` + ok + `,"routines":[{"name":"r","prompt":"p","cron":"every day"}]}`,
		"no prompt":      `{` + ok + `,"routines":[{"name":"r","prompt":"","cron":"0 8 * * *"}]}`,
		"bad skill id":   `{` + ok + `,"skills":["has space"]}`,
		"too many conns": `{` + ok + `,"connectors":["a","b","c","d","e","f","g","h","i","j","k","l","m"]}`,
	}
	for name, body := range cases {
		if _, err := Parse([]byte(body)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	big := `{` + ok + `,"description":"` + strings.Repeat("x", MaxFileBytes) + `"}`
	if _, err := Parse([]byte(big)); !errors.Is(err, ErrInvalid) {
		t.Errorf("oversized file accepted")
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{"Chief of Staff": "chief-of-staff", "  Bug -- Repro!! ": "bug-repro", "Ünïcode Bot": "n-code-bot", "": ""} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSkillsFooter(t *testing.T) {
	in := withSkillsFooter("Do the job.", []string{"a", "b"})
	body, skills := splitSkillsFooter(in)
	if body != "Do the job." || strings.Join(skills, ",") != "a,b" {
		t.Fatalf("got %q %v", body, skills)
	}
	if b, s := splitSkillsFooter("No footer here."); b != "No footer here." || s != nil {
		t.Fatalf("no footer: %q %v", b, s)
	}
}
