package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestScrubAgentsHidesModelErrors(t *testing.T) {
	in := []json.RawMessage{
		json.RawMessage(`{"id":"a1","status":"failed","error":"HTTP 429: rate limit exceeded"}`),
		json.RawMessage(`{"id":"a2","status":"failed","error":"command timed out"}`),
		json.RawMessage(`{"id":"a3","status":"running"}`),
	}
	out := scrubAgents(in)
	if s := string(out[0]); strings.Contains(s, "429") || !strings.Contains(s, "model service") {
		t.Fatalf("raw error leaked: %s", s)
	}
	if string(out[1]) != string(in[1]) || string(out[2]) != string(in[2]) {
		t.Fatalf("non-model agents changed: %s %s", out[1], out[2])
	}
	if !strings.Contains(string(in[0]), "429") {
		t.Fatal("input mutated")
	}
}

func TestScrubLaneHidesModelErrors(t *testing.T) {
	l := contracts.PlanLane{Status: contracts.TaskFailed, Error: "HTTP 429: rate limit", Summary: "HTTP 429: rate limit"}
	scrubLane(&l)
	if strings.Contains(l.Error+l.Summary, "429") {
		t.Fatalf("lane leaked: %+v", l)
	}
	k := contracts.PlanLane{Status: contracts.TaskFailed, Error: "no such file", Summary: "no such file"}
	scrubLane(&k)
	if k.Error != "no such file" || k.Summary != "no such file" {
		t.Fatalf("tool error changed: %+v", k)
	}
	d := contracts.PlanLane{Status: contracts.TaskDone, Summary: "notes on rate limit handling"}
	scrubLane(&d)
	if d.Summary != "notes on rate limit handling" {
		t.Fatalf("done summary changed: %q", d.Summary)
	}
}
