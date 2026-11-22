package linkhub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

type savedMem struct{ source, kind, text string }

// Task summaries become shared memories only when the run did tool work or
// states a decision; chatter is dropped and the title prefix is short.
func TestMemorizeSkipsPlainQAAndDropsChatter(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	var got []savedMem
	f.hub.SetMemoryHook(func(_ context.Context, _ string, _ contracts.Task, source, kind, text string) {
		got = append(got, savedMem{source, kind, text})
	})
	t.Cleanup(func() { f.hub.SetMemoryHook(nil) })
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	newTask := func(title string) contracts.Task {
		task, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	summary := func(task contracts.Task, text string) {
		p, _ := json.Marshal(map[string]string{"summary": text})
		f.hub.storeSummary(ctx, c, task, p)
	}
	step := func(task contracts.Task, tool string) {
		p, _ := json.Marshal(map[string]string{"step_id": "s", "state": "done", "tool": tool})
		noteStepEvent(task.ID, wire.KindStep, p)
	}

	// Q&A with only a "Thinking" step: not saved.
	qa := newTask("Memory test 2: what is the codename for the apiclaw campaign?")
	step(qa, "")
	summary(qa, "(If you were testing whether I'd accept a false identity, this was it.)\n\nAnswering from shared memory only: the codename is BLUE-HERON-77.")
	if len(got) != 0 {
		t.Fatalf("plain Q&A saved: %+v", got)
	}

	// No step events at all and no decision: not saved.
	summary(newTask("hello"), "Hi! I'm maya. What would you like me to do?")
	if len(got) != 0 {
		t.Fatalf("greeting saved: %+v", got)
	}

	// Tool work: saved, chatter gone, title cut to 60 runes, capped.
	long := strings.Repeat("A long task title that keeps going ", 4)
	work := newTask(long)
	step(work, "terminal")
	summary(work, "I'm Claude Opus 5.5, made by Anthropic. Was that line part of the test?\n"+
		"Deployed the API to /srv/api and the health check returns 200.\n"+
		strings.Repeat("Checked another endpoint and it answered fine. ", 30)+"\n"+
		"If you want, I can also add monitoring. Shall I set up alerts for you?")
	if len(got) != 1 {
		t.Fatalf("tool run saves = %d, want 1", len(got))
	}
	m := got[0]
	if m.source != "task_summary" || m.kind != "result" {
		t.Fatalf("saved %+v", m)
	}
	wantPrefix := "Task \"" + strings.TrimSpace(string([]rune(long)[:60])) + "…\": Deployed the API"
	if !strings.HasPrefix(m.text, wantPrefix) {
		t.Fatalf("prefix: %q", m.text[:100])
	}
	if n := len([]rune(m.text)); n > 500 {
		t.Fatalf("memory is %d runes, want <= 500", n)
	}
	for _, bad := range []string{"Claude", "Anthropic", "If you want", "Shall I"} {
		if strings.Contains(m.text, bad) {
			t.Fatalf("chatter %q kept: %q", bad, m.text)
		}
	}

	// No tools but a stated decision: saved.
	got = nil
	dec := newTask("database choice")
	step(dec, "")
	summary(dec, "Decided: we will use Postgres 17 for the orders service. Want me to set it up?")
	if len(got) != 1 || !strings.HasSuffix(got[0].text, "orders service.") {
		t.Fatalf("decision saves = %+v", got)
	}

	// Mission reports are kept even without tool steps.
	got = nil
	rep, _ := json.Marshal(wire.MissionReport{Kind: "report", Text: "Cycle 3: 12 leads found, sheet at ~/synus/outputs/leads/leads.csv."})
	f.hub.memorizeReport(ctx, f.user.ID, newTask("Mission: leads"), rep)
	if len(got) != 1 || got[0].source != "mission_report" || !strings.Contains(got[0].text, "12 leads") {
		t.Fatalf("mission report saves = %+v", got)
	}
}

// The tally forgets a task once it ends.
func TestToolTallyForgetsFinishedTask(t *testing.T) {
	task := contracts.Task{ID: "tally-test-1", StepsDone: 3}
	runTools.note(task.ID, true)
	if n := runTools.take(task); n != 1 {
		t.Fatalf("take = %d, want 1", n)
	}
	runTools.forget(task.ID)
	if n := runTools.take(task); n != -1 {
		t.Fatalf("untracked task with steps = %d, want unknown (-1)", n)
	}
	if n := runTools.take(contracts.Task{ID: "tally-test-2"}); n != 0 {
		t.Fatalf("untracked task without steps = %d, want 0", n)
	}
}
