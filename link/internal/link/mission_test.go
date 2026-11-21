package link

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/vault"
)

func TestParseMissionReportClampsAndValidates(t *testing.T) {
	if _, err := parseMissionReport([]byte(`{"kind":"explode","text":"x"}`), "t1"); err == nil {
		t.Fatal("unknown kind accepted")
	}
	if _, err := parseMissionReport([]byte(`not json`), "t1"); err == nil {
		t.Fatal("bad json accepted")
	}
	needs := []any{}
	for i := 0; i < 30; i++ {
		needs = append(needs, strings.Repeat("n", 300))
	}
	needs = append(needs, 5)
	b, _ := json.Marshal(map[string]any{"task_id": "other", "kind": "BLOCK",
		"text": strings.Repeat("é", 5000) + " sk-abcdefghijklmnopqrstuvwxyz", "needs": needs})
	rep, err := parseMissionReport(b, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if rep.TaskID != "t1" || rep.Kind != "block" || len([]rune(rep.Text)) > maxMissionText || len(rep.Needs) != maxMissionNeeds ||
		len([]rune(rep.Needs[0])) != maxMissionNeed {
		t.Fatalf("%+v", rep)
	}
	b, _ = json.Marshal(map[string]any{"kind": "report", "text": "key sk-abcdefghijklmnopqrstuvwxyz done"})
	if rep, _ := parseMissionReport(b, "t1"); strings.Contains(rep.Text, "sk-abc") {
		t.Fatalf("secret not redacted: %q", rep.Text)
	}
}

func TestMissionFileRejectsUnsafeTaskIDs(t *testing.T) {
	for _, id := range []string{"", "..", "../x", "a/b", `a\b`, ".", strings.Repeat("a", 200)} {
		if p := missionFile("/d", id); p != "" {
			t.Fatalf("%q -> %q", id, p)
		}
	}
	if p := missionFile("/d", "task_1"); p != filepath.Join("/d", "task_1.json") {
		t.Fatal(p)
	}
}

func TestTakeMissionReportReadsAndDeletes(t *testing.T) {
	dir := t.TempDir()
	if _, ok, err := takeMissionReport(dir, "t1", "t1"); ok || err != nil {
		t.Fatalf("no file: %v %v", ok, err)
	}
	p := filepath.Join(dir, "t1.json")
	writeFile(t, p, `{"task_id":"t1","kind":"done","text":"All 40 pages checked.","needs":[]}`)
	rep, ok, err := takeMissionReport(dir, "t1", "t1")
	if !ok || err != nil || rep.Kind != "done" || rep.Text != "All 40 pages checked." || rep.Needs != nil {
		t.Fatalf("%+v %v %v", rep, ok, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("report file not deleted")
	}
	writeFile(t, p, `{"kind":"nope"}`)
	if _, ok, _ := takeMissionReport(dir, "t1", "t1"); ok {
		t.Fatal("invalid report accepted")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("invalid report file not deleted")
	}
}

func TestMissionsDir(t *testing.T) {
	t.Setenv(MissionsDirEnv, "")
	if got := missionsDir(filepath.Join("/home", "agent", ".hermes")); got != filepath.Join("/home", "agent", ".synus", "missions") {
		t.Fatal(got)
	}
	t.Setenv(MissionsDirEnv, "/var/lib/synus-missions")
	if got := missionsDir("/x"); got != "/var/lib/synus-missions" {
		t.Fatal(got)
	}
}

func TestCleanTracker(t *testing.T) {
	cases := map[string]string{"": defaultTracker, "../etc/passwd": defaultTracker, "/etc/x": defaultTracker,
		"~/x": defaultTracker, `C:\x`: defaultTracker, "docs/PLAN.md": "docs/PLAN.md", "a/../../b": defaultTracker}
	for in, want := range cases {
		if got := cleanTracker(in); got != want {
			t.Fatalf("%q -> %q want %q", in, got, want)
		}
	}
}

func TestApplyBypassSetsBodyFieldsWhenTheClientHasThem(t *testing.T) {
	rr := hermes.RunRequest{Input: "x"}
	applied := applyBypass(&rr)
	b, _ := json.Marshal(rr)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	if !applied || body["approval_mode"] != "off" || body["subagent_auto_approve"] != true {
		t.Fatalf("applied=%v body %s", applied, b)
	}
	// An ordinary run sends neither field (omitempty), so the agent keeps its own approval mode.
	plain, _ := json.Marshal(hermes.RunRequest{Input: "x"})
	if strings.Contains(string(plain), "approval_mode") || strings.Contains(string(plain), "subagent_auto_approve") {
		t.Fatalf("plain run body %s", plain)
	}
	if !bypassOn(RunData{Approvals: "bypass"}) || bypassOn(RunData{Approvals: "ask"}) || bypassOn(RunData{}) {
		t.Fatal("bypassOn")
	}
}

func TestRunInstructionsForAutonomyBlocks(t *testing.T) {
	vaultLabelsFn = func(ctx context.Context) []vaultLabel { return nil }
	t.Cleanup(func() { vaultLabelsFn = defaultVaultLabels })
	d := RunData{TaskID: "task-9", ThreadID: "thr-9", Mode: "fast",
		Mission:  &RunMission{Goal: "Grow the newsletter to 1000 readers", Cycle: 3, LastReport: "Wrote 2 posts.", Tracker: "../x"},
		FollowUp: &RunFollowUp{AgentID: "a1", Name: "Researcher", Goal: "find 10 leads", Summary: "Found 7 leads.", Files: []string{"leads.csv"}},
	}
	got := runInstructionsFor(d, "node-1", []rosterModel{{Provider: "custom:synus-ab", Model: "claude-opus-5-5", Tier: "strong", Label: "Claude Opus 5.5"}})
	for _, want := range []string{
		"\nThread id: thr-9\n", "\nTask id: task-9", "Cycle 3.", "Grow the newsletter to 1000 readers", "Wrote 2 posts.",
		"Tracker: TRACKER.md", "synus-mission report --task task-9", "synus-mission block --task task-9", "synus-mission done --task task-9",
		`strong: Claude Opus 5.5 (model "claude-opus-5-5", provider "custom:synus-ab")`,
		"for Researcher, a helper that already finished", "find 10 leads", "Found 7 leads.", "- leads.csv",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	// Nothing extra for an ordinary run, but the id lines are always there.
	plain := runInstructionsFor(RunData{TaskID: "task-1", ThreadID: "thr-1"}, "node-1", nil)
	if strings.Contains(plain, "Mission") || strings.Contains(plain, "Follow-up") || strings.Contains(plain, "Models for helpers") ||
		!strings.Contains(plain, "Thread id: thr-1") {
		t.Fatal(plain)
	}
}

func TestMissionRunReportsAtRunEnd(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(MissionsDirEnv, dir)
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	e.hub.send(t, c, TypeRun, RunData{
		TaskID: "task-m", ThreadID: "thr-m", Mode: "fast", Approvals: "bypass",
		Messages: []ChatMessage{{Role: "user", Content: "keep going"}},
		Model:    ModelSel{SecretID: "sec-1", Provider: "openai", Model: "gpt-5"},
		Models: []RunModel{{SecretID: "sec-1", Model: "gpt-5", Tier: "strong", Label: "GPT-5"},
			{SecretID: "bad id!", Model: "x", Tier: "fast"}, {SecretID: "sec-unknown", Model: "m-2", Tier: "cheap"}},
		Mission: &RunMission{Goal: "Ship the docs site", Cycle: 2, LastReport: "Built the index."},
	})
	body := <-e.agent.started
	runID := body["_run_id"].(string)
	ins, _ := body["instructions"].(string)
	for _, want := range []string{"Thread id: thr-m", "Task id: task-m", "Ship the docs site", "synus-mission report --task task-m",
		`(model "gpt-5", provider "` + vault.ProviderRef("sec-1") + `")`} {
		if !strings.Contains(ins, want) {
			t.Fatalf("missing %q in %s", want, ins)
		}
	}
	if strings.Contains(ins, "m-2") {
		t.Fatalf("unroutable roster key listed: %s", ins)
	}
	if body["approval_mode"] != "off" || body["subagent_auto_approve"] != true {
		t.Fatalf("bypass not sent: %v", body)
	}

	// The run is told a report key (task id + nonce); a file under the bare task id is a forgery.
	m := regexp.MustCompile(`synus-mission report --task (task-m\.[0-9a-f]{16}) `).FindStringSubmatch(ins)
	if m == nil {
		t.Fatalf("no report key in %s", ins)
	}
	keyFile := filepath.Join(dir, m[1]+".json")
	writeFile(t, filepath.Join(dir, "task-m.json"), `{"task_id":"task-m","kind":"done","text":"Planted by another run."}`)
	writeFile(t, keyFile, `{"task_id":"task-m","kind":"block","text":"Need a login.","needs":["Connect Gmail"]}`)
	e.agent.emit(runID, map[string]any{"event": "run.completed", "output": "Cycle done."})
	e.agent.close(runID)
	seen := e.hub.waitFor(t, "task done", taskDone("task-m"))
	repAt, doneAt := -1, -1
	for i, ev := range events(t, seen) {
		if ev.Kind == KindMissionReport {
			repAt = i
			if ev.Payload["kind"] != "block" || ev.Payload["text"] != "Need a login." || ev.Payload["task_id"] != "task-m" {
				t.Fatalf("%v", ev.Payload)
			}
			if n, _ := ev.Payload["needs"].([]any); len(n) != 1 || n[0] != "Connect Gmail" {
				t.Fatalf("needs %v", ev.Payload["needs"])
			}
		}
		if ev.Kind == KindTaskUpdate && ev.Payload["status"] == "done" {
			doneAt = i
		}
	}
	if repAt < 0 || doneAt < repAt {
		t.Fatalf("mission_report at %d, done at %d: %s", repAt, doneAt, summarize(seen))
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err1 := os.Stat(keyFile)
		_, err2 := os.Stat(filepath.Join(dir, "task-m.json"))
		if os.IsNotExist(err1) && os.IsNotExist(err2) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("report file not deleted")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCronRunCarriesOriginThread(t *testing.T) {
	e, a := cronEnv(t)
	a.set(cronJob("0123456789ab", "Daily", map[string]any{
		"synus_origin_thread": "thr-origin",
		"synus_run": map[string]any{"seq": 1, "at": time.Now().UTC().Format(time.RFC3339Nano), "ok": true, "status": "ok",
			"output": "ok", "origin_thread": "thr-run"},
	}))
	c := e.start(t)
	seen := e.hub.waitFor(t, "schedule_run", isType(TypeScheduleRun))
	var d ScheduleRunData
	_ = json.Unmarshal(seen[len(seen)-1].Data, &d)
	if d.OriginThread != "thr-run" {
		t.Fatalf("%+v", d)
	}
	ackRun(t, e, c, seen[len(seen)-1], "task-1", "thr-run")
	if cleanOriginThread("bad thread\n") != "" || cleanOriginThread(" thr-1 ") != "thr-1" {
		t.Fatal("cleanOriginThread")
	}
}
