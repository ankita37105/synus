package orch

import (
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// capLink is a fakeLink that also reports heartbeat capacity (like *linkhub.Hub).
type capLink struct {
	*fakeLink
	caps map[string]contracts.NodeCapacity
}

func (c *capLink) Capacity(id string) (contracts.NodeCapacity, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.caps[id]
	return v, ok
}

func (c *capLink) set(id string, v contracts.NodeCapacity) {
	c.mu.Lock()
	c.caps[id] = v
	c.mu.Unlock()
}

// ResolveServer scores free capacity first (contract 6.2): a full server is skipped while
// another ready server has room, even when the full one has the lower CPU/mem score.
func TestResolveServer_CapacityFirst(t *testing.T) {
	e := newEnv(t)
	cl := &capLink{fakeLink: e.link, caps: map[string]contracts.NodeCapacity{}}
	e.o = New(e.st, cl, nil)
	e.o.SummaryGrace = 50 * time.Millisecond
	t.Cleanup(e.o.Close)

	a := e.node("a", nodeOpt{cpu: 10, memPct: 20}) // lower load score
	b := e.node("b", nodeOpt{cpu: 50, memPct: 50})
	pick := func() string {
		t.Helper()
		r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto"})
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		return r.Node.Name
	}
	// No capacity reported anywhere: the load score decides, as before.
	if n := pick(); n != "a" {
		t.Fatalf("no capacity: picked %s, want a", n)
	}
	// a is full (runs would queue), b has room: b.
	cl.set(a.ID, contracts.NodeCapacity{MaxRuns: 10, Running: 10})
	cl.set(b.ID, contracts.NodeCapacity{MaxRuns: 10, Running: 2})
	if n := pick(); n != "b" {
		t.Fatalf("a full: picked %s, want b", n)
	}
	// Both have room: more free slots win (a 64-slot server over a busy 10-slot one).
	cl.set(a.ID, contracts.NodeCapacity{MaxRuns: 64, Running: 10})
	if n := pick(); n != "a" {
		t.Fatalf("a roomier: picked %s, want a", n)
	}
	// Equal free slots: the load score breaks the tie.
	cl.set(a.ID, contracts.NodeCapacity{MaxRuns: 24, Running: 4, Queued: 0})
	cl.set(b.ID, contracts.NodeCapacity{MaxRuns: 24, Running: 2, Queued: 2})
	if n := pick(); n != "a" {
		t.Fatalf("tie: picked %s, want a", n)
	}
	// Both full: the one with fewer waiting runs (still picked: the link queues the run).
	cl.set(a.ID, contracts.NodeCapacity{MaxRuns: 10, Running: 10, Queued: 5})
	cl.set(b.ID, contracts.NodeCapacity{MaxRuns: 10, Running: 10, Queued: 1})
	if n := pick(); n != "b" {
		t.Fatalf("both full: picked %s, want b", n)
	}
	// A server that reports nothing counts as the agent default (10) minus its running tasks.
	c := e.node("c", nodeOpt{cpu: 90, memPct: 80})
	if n := pick(); n != c.Name {
		t.Fatalf("unreported server with room: picked %s, want c", n)
	}
	// A server with no cap (max_runs 0) always has room.
	cl.set(b.ID, contracts.NodeCapacity{MaxRuns: 0, Running: 50})
	if n := pick(); n != "b" {
		t.Fatalf("uncapped: picked %s, want b", n)
	}
}
