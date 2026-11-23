package link

import (
	"strings"
	"testing"
)

// A hub-scheduled mission cycle starts a new agent session (body session_id, no history) and
// carries the handoff in its instructions; the next user message of the thread continues that
// session, and the next cycle starts another one. The header key stays the thread id.
func TestFreshCycleSessionAndUserMessageFollowsIt(t *testing.T) {
	t.Setenv(MissionsDirEnv, t.TempDir())
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	finish := func(s startCall, task string) {
		ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "ok"})
		ra.closeRun(s.RunID)
		e.hub.waitFor(t, task+" done", taskDone(task))
	}

	// A plain chat run first: today's behaviour (history, no session_id).
	e.hub.send(t, c, TypeRun, runData("t0", "thr-M", userMsg("hi")))
	s0 := ra.waitStart(t, 1)
	if _, has := s0.Body["session_id"]; has || s0.SessionKey != "thr-M" {
		t.Fatalf("plain run: %+v", s0)
	}
	finish(s0, "t0")

	cycle := func(task string, n int) RunData {
		d := runData(task, "thr-M", userMsg("hi"), ChatMessage{Role: "assistant", Content: "hello"}, userMsg("Keep working (cycle)"))
		d.Mission = &RunMission{Goal: "Grow traffic", Cycle: n, LastReport: "wrote 3 posts", Notes: "- (srv) login page is /admin", FreshSession: true}
		return d
	}
	e.hub.send(t, c, TypeRun, cycle("c1", 1))
	s1 := ra.waitStart(t, 2)
	sid1, _ := s1.Body["session_id"].(string)
	if sid1 != cycleSessionID("thr-M", "c1") || s1.SessionKey != "thr-M" {
		t.Fatalf("cycle 1 session: %q key %q", sid1, s1.SessionKey)
	}
	if _, has := s1.Body["conversation_history"]; has {
		t.Fatalf("fresh cycle sent the thread history: %v", s1.Body["conversation_history"])
	}
	ins, _ := s1.Body["instructions"].(string)
	for _, want := range []string{"Grow traffic", "wrote 3 posts", "login page is /admin", "team notes board", "fresh session"} {
		if !strings.Contains(ins, want) {
			t.Fatalf("handoff lacks %q: %s", want, ins)
		}
	}
	finish(s1, "c1")

	// A user message between cycles lands in cycle 1's session, without history.
	e.hub.send(t, c, TypeRun, runData("u1", "thr-M", userMsg("hi"), userMsg("also post on reddit")))
	s2 := ra.waitStart(t, 3)
	if s2.Body["session_id"] != sid1 {
		t.Fatalf("user message session %v, want %s", s2.Body["session_id"], sid1)
	}
	if _, has := s2.Body["conversation_history"]; has {
		t.Fatalf("user message resent history")
	}
	finish(s2, "u1")

	// The next cycle gets a new session.
	e.hub.send(t, c, TypeRun, cycle("c2", 2))
	s3 := ra.waitStart(t, 4)
	if sid, _ := s3.Body["session_id"].(string); sid == sid1 || sid != cycleSessionID("thr-M", "c2") {
		t.Fatalf("cycle 2 session %q", sid)
	}
	finish(s3, "c2")
	if got := e.h.runs().threadSession("thr-M"); got != cycleSessionID("thr-M", "c2") {
		t.Fatalf("thread session %q", got)
	}
}

// A user-message mission turn (no fresh_session) continues the thread's session.
func TestMissionTurnWithoutFreshSessionKeepsSession(t *testing.T) {
	d := runData("t1", "thr", userMsg("go"))
	d.Mission = &RunMission{Goal: "g", Cycle: 1}
	s := &runStore{}
	if sid, fresh := s.runSession(d); fresh || sid != "" {
		t.Fatalf("mission turn: %q %v", sid, fresh)
	}
	d.Mission.FreshSession = true
	if sid, fresh := s.runSession(d); !fresh || sid != "synus_thr_t1" {
		t.Fatalf("fresh cycle: %q %v", sid, fresh)
	}
}

func TestCycleSessionIDIsSafe(t *testing.T) {
	id := cycleSessionID("thr:a/b", strings.Repeat("x", 300))
	if len(id) > maxCycleSessionID || strings.ContainsAny(id, ":/.") || !strings.HasPrefix(id, "synus_thr-a-b_") {
		t.Fatalf("id %q", id)
	}
}
