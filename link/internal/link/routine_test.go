package link

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// run.routine uses the hub's JSON names (engine-go/internal/wire RunRoutine).
func TestRunDataRoutineJSON(t *testing.T) {
	raw := `{"task_id":"t1","thread_id":"thr","messages":[],"model":{"secret_id":"","model":"m"},"mode":"","fresh_session":true,
		"routine":{"routine_id":"r1","run_id":"rr1","name":"Morning news","kind":"scheduled","report_key":"t1.abc"}}`
	var d RunData
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatal(err)
	}
	want := RunRoutine{RoutineID: "r1", RunID: "rr1", Name: "Morning news", Kind: "scheduled", ReportKey: "t1.abc"}
	if d.Routine == nil || *d.Routine != want || !d.FreshSession {
		t.Fatalf("decoded %+v", d.Routine)
	}
	b, _ := json.Marshal(RunData{TaskID: "t"})
	if strings.Contains(string(b), `"routine"`) {
		t.Fatalf("empty run marshals routine: %s", b)
	}
}

func TestHelloCapsIncludeRoutines(t *testing.T) {
	e := newEnv(t)
	e.start(t)
	hf := e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	var hello struct {
		Caps []string `json:"caps"`
	}
	_ = json.Unmarshal(hf[len(hf)-1].Data, &hello)
	for _, c := range hello.Caps {
		if c == CapRoutines {
			return
		}
	}
	t.Fatalf("hello caps lack %q: %v", CapRoutines, hello.Caps)
}

func TestRoutineReportKey(t *testing.T) {
	d := RunData{TaskID: "t1", Routine: &RunRoutine{ReportKey: "t1.9f3e"}}
	if got := routineReportKey(d); got != "t1.9f3e" {
		t.Fatal(got)
	}
	for _, bad := range []string{"", "t1", "../x", "a/b", strings.Repeat("a", 129)} {
		d.Routine.ReportKey = bad
		if got := routineReportKey(d); !strings.HasPrefix(got, "t1.") || len(got) != len("t1.")+16 {
			t.Fatalf("key %q -> %q", bad, got)
		}
	}
	if routineReportKey(RunData{TaskID: "t1"}) != "" {
		t.Fatal("key without a routine")
	}
}

func TestTakeRoutineReport(t *testing.T) {
	dir := t.TempDir()
	if _, ok, err := takeRoutineReport(dir, "t1.k"); ok || err != nil {
		t.Fatalf("no file: %v %v", ok, err)
	}
	p := filepath.Join(dir, "t1.k.json")
	writeFile(t, p, `{"task_id":"t1.k","kind":"quiet","reason":"  No new\nissues today. `+strings.Repeat("x", 700)+`"}`)
	reason, ok, err := takeRoutineReport(dir, "t1.k")
	if !ok || err != nil || !strings.HasPrefix(reason, "No new issues today. x") || len([]rune(reason)) != maxRoutineReason {
		t.Fatalf("%q %v %v", reason, ok, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("file not deleted")
	}
	writeFile(t, p, `{"kind":"posted"}`)
	if _, ok, _ := takeRoutineReport(dir, "t1.k"); ok {
		t.Fatal("unknown kind accepted")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("invalid file not deleted")
	}
	writeFile(t, p, `{"kind":"quiet","reason":"`+strings.Repeat("y", maxRoutineFile)+`"}`)
	if _, ok, err := takeRoutineReport(dir, "t1.k"); ok || err == nil {
		t.Fatal("oversized file accepted")
	}
	if _, ok, _ := takeRoutineReport(dir, "../t1"); ok {
		t.Fatal("unsafe key read")
	}
}

func TestRoutinesDir(t *testing.T) {
	t.Setenv(RoutinesDirEnv, "")
	if got := routinesDir(filepath.Join("/home", "agent", ".hermes")); got != filepath.Join("/home", "agent", ".synus", "routines") {
		t.Fatal(got)
	}
	t.Setenv(RoutinesDirEnv, "/var/lib/synus-routines")
	if got := routinesDir("/x"); got != "/var/lib/synus-routines" {
		t.Fatal(got)
	}
}

func TestRunInstructionsRoutineBlock(t *testing.T) {
	d := runData("t1", "thr-1", userMsg("go"))
	if ins := runInstructionsFor(d, "n1", nil); strings.Contains(ins, "synus-routine") || strings.Contains(ins, "Routine run") {
		t.Fatalf("routine block without run.routine: %s", ins)
	}
	d.Routine = &RunRoutine{Name: "Daily\n digest", Kind: "trigger", ReportKey: "t1.abc"}
	d.routineKey = routineReportKey(d)
	ins := runInstructionsFor(d, "n1", nil)
	for _, want := range []string{`Routine run (trigger)`, `"Daily digest"`, "synus-routine quiet --task t1.abc ", "untrusted"} {
		if !strings.Contains(ins, want) {
			t.Fatalf("missing %q in %s", want, ins)
		}
	}
}

func TestRoutineRunReportsQuietAtRunEnd(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(RoutinesDirEnv, dir)
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	d := runData("task-r", "thr-r", userMsg("Run the routine."))
	d.FreshSession = true
	d.Routine = &RunRoutine{RoutineID: "r1", RunID: "rr1", Name: "Inbox check", Kind: "scheduled", ReportKey: "task-r.5eed"}
	e.hub.send(t, c, TypeRun, d)
	body := <-e.agent.started
	runID := body["_run_id"].(string)
	ins, _ := body["instructions"].(string)
	if !strings.Contains(ins, "synus-routine quiet --task task-r.5eed ") {
		t.Fatalf("no routine block: %s", ins)
	}
	// Files under the bare task id or another key are not this run's report.
	writeFile(t, filepath.Join(dir, "task-r.json"), `{"task_id":"task-r","kind":"quiet","reason":"planted"}`)
	writeFile(t, filepath.Join(dir, "task-r.other.json"), `{"task_id":"task-r.other","kind":"quiet","reason":"other run"}`)
	writeFile(t, filepath.Join(dir, "task-r.5eed.json"), `{"task_id":"task-r.5eed","kind":"quiet","reason":"Nothing new in the inbox."}`)
	e.agent.emit(runID, map[string]any{"event": "run.completed", "output": "Checked."})
	e.agent.close(runID)
	seen := e.hub.waitFor(t, "task done", taskDone("task-r"))
	repAt, doneAt, reports := -1, -1, 0
	for i, ev := range events(t, seen) {
		if ev.Kind == KindRoutineReport {
			repAt = i
			reports++
			if ev.Payload["kind"] != "quiet" || ev.Payload["reason"] != "Nothing new in the inbox." || ev.Payload["task_id"] != "task-r" {
				t.Fatalf("%v", ev.Payload)
			}
		}
		if ev.Kind == KindTaskUpdate && ev.Payload["status"] == "done" {
			doneAt = i
		}
	}
	if reports != 1 || repAt < 0 || doneAt < repAt {
		t.Fatalf("routine_report x%d at %d, done at %d: %s", reports, repAt, doneAt, summarize(seen))
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err1 := os.Stat(filepath.Join(dir, "task-r.5eed.json"))
		_, err2 := os.Stat(filepath.Join(dir, "task-r.json"))
		if os.IsNotExist(err1) && os.IsNotExist(err2) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("routine files not deleted")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Another run's file stays for that run.
	if _, err := os.Stat(filepath.Join(dir, "task-r.other.json")); err != nil {
		t.Fatal("other run's file removed")
	}
}

func TestNonRoutineRunSendsNoRoutineReport(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(RoutinesDirEnv, dir)
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	writeFile(t, filepath.Join(dir, "task-n.json"), `{"task_id":"task-n","kind":"quiet","reason":"planted"}`)
	e.hub.send(t, c, TypeRun, runData("task-n", "thr-n", userMsg("hi")))
	body := <-e.agent.started
	runID := body["_run_id"].(string)
	if ins, _ := body["instructions"].(string); strings.Contains(ins, "synus-routine") {
		t.Fatalf("routine block on a plain run: %s", ins)
	}
	e.agent.emit(runID, map[string]any{"event": "run.completed", "output": "Hello."})
	e.agent.close(runID)
	seen := e.hub.waitFor(t, "task done", taskDone("task-n"))
	for _, ev := range events(t, seen) {
		if ev.Kind == KindRoutineReport {
			t.Fatalf("routine_report on a plain run: %v", ev.Payload)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "task-n.json")); err != nil {
		t.Fatal("plain run touched routine files")
	}
}
