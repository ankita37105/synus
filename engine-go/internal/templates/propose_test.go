package templates

import (
	"errors"
	"strings"
	"testing"
)

func TestProposeFromStarter(t *testing.T) {
	find := func(q string) (string, bool) {
		if strings.EqualFold(q, "github") {
			return "github-mcp", true
		}
		return "", false
	}
	m, based, err := Propose(Answers{Job: "Watch our GitHub releases and tell me what changed in each release", When: "weekdays", Apps: []string{"GitHub", "Nonexistent"}}, find)
	if err != nil {
		t.Fatal(err)
	}
	if based != "release-watcher" {
		t.Errorf("based_on = %q, want release-watcher", based)
	}
	if len(m.Routines) != 1 || m.Routines[0].Cron != "0 9 * * 1-5" {
		t.Errorf("routines %+v", m.Routines)
	}
	if len(m.Connectors) != 1 || m.Connectors[0] != "github-mcp" {
		t.Errorf("connectors %v", m.Connectors)
	}
	if !strings.Contains(m.Instructions, "Watch our GitHub releases") {
		t.Errorf("job missing from instructions")
	}
}

func TestProposeFreeform(t *testing.T) {
	m, based, err := Propose(Answers{Job: "Water reminders for my plants", Name: "Plant Pal"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if based != "" || m.Name != "Plant Pal" || len(m.Routines) != 0 || m.Slug != "plant-pal" {
		t.Fatalf("got %q %+v", based, m)
	}
	if _, _, err := Propose(Answers{Job: "  "}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty job: %v", err)
	}
}
