package orch

import (
	"testing"

	"github.com/synus/hub/internal/wire"
)

// run.live_output is only set for a link that announced CapLiveOutput: an older link never gets
// the field and so never sends step_output events.
func TestBuildRun_LiveOutputOnlyForCapNode(t *testing.T) {
	e, _ := newBotEnv(t)
	old := e.node("old", nodeOpt{})
	if run := e.build(e.chat(old, "", "npm install")); run.LiveOutput {
		t.Fatal("old link got run.live_output")
	}
	cur := e.node("new", nodeOpt{})
	e.setCaps(cur, wire.CapSteer, wire.CapLiveOutput)
	if run := e.build(e.chat(cur, "", "npm install")); !run.LiveOutput {
		t.Fatal("CapLiveOutput link did not get run.live_output")
	}
}
