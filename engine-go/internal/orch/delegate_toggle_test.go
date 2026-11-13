package orch

import (
	"testing"

	"github.com/synus/hub/internal/wire"
)

func TestDelegate_NodeRefusingDelegationsIsSkippedByAuto(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{cpu: 90})
	b := e.node("b", nodeOpt{cpu: 1}) // the best server, but it refuses
	c := e.node("c", nodeOpt{cpu: 50})
	if _, err := e.o.SetAcceptDelegations(e.ctx, e.user, b.ID, false); err != nil {
		t.Fatal(err)
	}
	parent := e.running(a, "")
	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "work"})
	if !r.ok || r.ack.NodeID != c.ID {
		t.Fatalf("auto picked %+v, want %s (b refuses)", r, c.ID)
	}
}

func TestDelegate_ExplicitTargetThatRefusesIsDenied(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	if _, err := e.o.SetAcceptDelegations(e.ctx, e.user, b.ID, false); err != nil {
		t.Fatal(err)
	}
	parent := e.running(a, "")
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "work", Target: b.ID}), "delegation_refused")
	if len(e.link.of(b.ID, wire.FrameRun)) != 0 {
		t.Fatal("a refusing server received a run")
	}
}

func TestDelegate_RefusingServerStillWorksOnItself(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	if _, err := e.o.SetAcceptDelegations(e.ctx, e.user, a.ID, false); err != nil {
		t.Fatal(err)
	}
	parent := e.running(a, "")
	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "same box", Target: a.ID})
	if !r.ok || r.ack.NodeID != a.ID {
		t.Fatalf("delegating to the parent's own server must work: %+v", r)
	}
}

func TestDelegate_AllOthersRefuseAutoFindsNoServer(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	_, _ = e.o.SetAcceptDelegations(e.ctx, e.user, b.ID, false)
	parent := e.running(a, "")
	// a itself is a valid target for "auto" (the parent's server), so the child stays on a.
	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "x"})
	if !r.ok || r.ack.NodeID != a.ID {
		t.Fatalf("%+v", r)
	}
}

func TestAcceptDelegationsDefaultsOnAndToggles(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	if !AcceptsDelegations(n) {
		t.Fatal("new nodes must accept delegations by default")
	}
	off, err := e.o.SetAcceptDelegations(e.ctx, e.user, n.ID, false)
	if err != nil || AcceptsDelegations(off) {
		t.Fatalf("off: %+v %v", off, err)
	}
	got, _ := e.st.GetNode(e.ctx, e.user, n.ID)
	if AcceptsDelegations(got) {
		t.Fatal("setting was not persisted")
	}
	on, err := e.o.SetAcceptDelegations(e.ctx, e.user, n.ID, true)
	if err != nil || !AcceptsDelegations(on) {
		t.Fatalf("on: %+v %v", on, err)
	}
	if _, err := e.o.SetAcceptDelegations(e.ctx, "other-user", n.ID, false); err == nil {
		t.Fatal("another user changed the setting")
	}
}
