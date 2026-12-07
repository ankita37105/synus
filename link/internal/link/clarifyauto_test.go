package link

import (
	"strings"
	"testing"
)

// A message the user sends while the run waits on its own question answers that question at once.
func TestSteerAnswersOpenClarify(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("pick")))
	s := ra.waitStart(t, 1)
	ra.emit(s.RunID, map[string]any{"event": "clarify.request", "prompt_id": "q1", "execution_generation": 1, "question": "Which colour?", "choices": []string{"blue", "green"}})
	e.hub.waitFor(t, "clarify_request", func(f Frame) bool { return f.Type == TypeEvent && strings.Contains(string(f.Data), KindClarify) })

	fr := e.hub.send(t, c, TypeSteer, SteerData{TaskID: "t1", MessageID: "m1", Text: "just do it yourself"})
	got := e.hub.waitFor(t, "steer ack", ackFor(fr.ID))
	if a := lastAck(t, got); !a.OK {
		t.Fatalf("steer ack: %+v", a)
	}
	call := ra.waitCall(t, "clarify")
	if call.Body["answer"] != "just do it yourself" || call.Body["request_id"] != "q1" {
		t.Fatalf("clarify call: %+v", call)
	}
	read := false
	for _, f := range got {
		read = read || (f.Type == TypeEvent && strings.Contains(string(f.Data), KindSteerRead) && strings.Contains(string(f.Data), `"m1"`))
	}
	if !read {
		t.Fatalf("no steer_read for m1 before the ack: %s", summarize(got))
	}
	// The next message is a normal steer again (the question is answered).
	fr = e.hub.send(t, c, TypeSteer, SteerData{TaskID: "t1", MessageID: "m2", Text: "and hurry"})
	if a := lastAck(t, e.hub.waitFor(t, "steer ack 2", ackFor(fr.ID))); !a.OK {
		t.Fatalf("steer ack 2: %+v", a)
	}
	if call := ra.waitCall(t, "steer"); call.Body["input"] != "and hurry" {
		t.Fatalf("steer call: %+v", call)
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "done"})
	ra.closeRun(s.RunID)
	e.hub.waitFor(t, "done", taskDone("t1"))
}

// A login card in a Bypass mission cycle is skipped by the link; the run does not wait for it.
func TestBypassMissionSkipsLoginCard(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	d := runData("t1", "thr", userMsg("work"))
	d.Approvals = ApprovalsBypass
	d.Mission = &RunMission{Goal: "keep making backlinks", Cycle: 1}
	e.hub.send(t, c, TypeRun, d)
	s := ra.waitStart(t, 1)
	ra.emit(s.RunID, map[string]any{"event": "clarify.request", "prompt_id": "q7", "execution_generation": 1,
		"question": "I need a login.", "form": "vault_login", "origin": "https://proton.me/", "suggested_label": "Proton"})
	call := ra.waitCall(t, "clarify")
	if call.Body["request_id"] != "q7" || !strings.Contains(call.Body["answer"].(string), "skipped: the owner is away") {
		t.Fatalf("clarify call: %+v", call)
	}
	seen := e.hub.waitFor(t, "skip step", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), "skipped a login request")
	})
	for _, f := range seen {
		if f.Type == TypeEvent && strings.Contains(string(f.Data), "clarify_id") {
			t.Fatalf("the login card reached the hub: %s", f.Data)
		}
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "done"})
	ra.closeRun(s.RunID)
	e.hub.waitFor(t, "done", taskDone("t1"))
}

// With Bypass on, the agent's question is answered by the link and never reaches the user.
func TestBypassAnswersClarifyItself(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	d := runData("t1", "thr", userMsg("work"))
	d.Approvals = ApprovalsBypass
	e.hub.send(t, c, TypeRun, d)
	s := ra.waitStart(t, 1)
	ra.emit(s.RunID, map[string]any{"event": "clarify.request", "prompt_id": "q9", "execution_generation": 1, "question": "Which unblock?", "choices": []string{"A (Recommended)", "B"}})
	call := ra.waitCall(t, "clarify")
	if call.Body["request_id"] != "q9" || !strings.Contains(call.Body["answer"].(string), "work on your own") {
		t.Fatalf("clarify call: %+v", call)
	}
	seen := e.hub.waitFor(t, "auto step", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), "decided on its own")
	})
	for _, f := range seen {
		if f.Type == TypeEvent && strings.Contains(string(f.Data), "clarify_id") {
			t.Fatalf("the question reached the hub: %s", f.Data)
		}
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "done"})
	ra.closeRun(s.RunID)
	e.hub.waitFor(t, "done", taskDone("t1"))
}
