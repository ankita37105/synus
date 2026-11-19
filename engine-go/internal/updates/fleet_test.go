package updates

import (
	"testing"

	"github.com/synus/hub/internal/linkhub"
)

func TestFleetSnapshot(t *testing.T) {
	r, _, _ := rolloutRig(t)
	for _, id := range []string{"n1", "n2"} {
		hello(r, id, "1.0")
	}
	tg, nodes := r.s.Fleet()
	if !tg.Have || tg.AgentVersion != "2.0" || tg.LinkVersion != "1.0" || tg.ReleaseID != "2.0__1.0" {
		t.Fatalf("target = %+v", tg)
	}
	n1, n2 := nodes["n1"], nodes["n2"]
	if !n1.Known || n1.UserID != "u" || n1.AgentVersion != "1.0" {
		t.Fatalf("n1 = %+v", n1)
	}
	if n1.Active != ComponentAgent || n1.ActiveVersion != "2.0" || !n1.Canary || !n1.RolloutAllowed {
		t.Fatalf("n1 must be the updating canary: %+v", n1)
	}
	if n2.Active != "" || n2.Canary || n2.RolloutAllowed || len(n2.Queued) != 0 {
		t.Fatalf("n2 waits for the canary: %+v", n2)
	}

	r.l.last("n1").done(linkhub.Ack{OK: false}, nil)
	_, nodes = r.s.Fleet()
	n1 = nodes["n1"]
	if n1.Active != "" || n1.Failed[ComponentAgent] != "2.0" || len(n1.Results) != 1 || n1.Results[0].OK {
		t.Fatalf("n1 after failure = %+v", n1)
	}
	hello(r, "n1", "1.0")
	_, nodes = r.s.Fleet()
	if !nodes["n1"].RolloutFailed {
		t.Fatalf("n1 must count as failing: %+v", nodes["n1"])
	}
	// Read-only: a snapshot never changes the queue or the rollout.
	before := len(r.l.frames())
	r.s.Fleet()
	if len(r.l.frames()) != before || r.s.Rollout().Phase != PhasePaused {
		t.Fatal("Fleet changed scheduler state")
	}
}

func TestFleetWithoutRollout(t *testing.T) {
	r := newRig(t, 1)
	hello(r, "a", "1.0")
	hello(r, "b", "1.0")
	_, nodes := r.s.Fleet()
	if !nodes["a"].RolloutAllowed || !nodes["b"].RolloutAllowed {
		t.Fatalf("no rollout gate: everyone allowed: %+v", nodes)
	}
	act, q := 0, 0
	for _, n := range nodes {
		if n.Active != "" {
			act++
		}
		q += len(n.Queued)
	}
	if act != 1 || q < 1 {
		t.Fatalf("cap 1: active=%d queued=%d", act, q)
	}
}
