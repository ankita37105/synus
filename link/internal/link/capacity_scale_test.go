package link

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Contract 6.1: heartbeat capacity {max_runs, running, queued, max_helpers, helpers_running}.
func TestScaleHeartbeatCapacity(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("gateway:\n  api_server:\n    max_concurrent_runs: 24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &Handler{Home: home, tasks: map[string]*taskState{}}
	t.Cleanup(func() { runQueues.Delete(h) })
	t1, t2 := &taskState{taskID: "t1"}, &taskState{taskID: "t2"}
	h.tasks["t1"], h.tasks["t2"] = t1, t2
	b := &agentBook{agents: map[string]*agentEntry{}}
	for i, st := range []string{agentRunning, agentWaiting, agentQueued, agentPaused, agentDone, agentRunning} {
		b.agents[fmt.Sprintf("a%d", i)] = &agentEntry{a: subAgent{Status: st}}
	}
	agentBooks.Store(t1, b)
	t.Cleanup(func() { agentBooks.Delete(t1) })

	c := &Client{H: h}
	raw, err := json.Marshal(c.sample())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Capacity map[string]int `json:"capacity"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"max_runs": 24, "running": 2, "queued": 0, "max_helpers": maxAgentsPerTask, "helpers_running": 3}
	for k, v := range want {
		if n, ok := got.Capacity[k]; !ok || n != v {
			t.Errorf("capacity.%s = %d (present %v), want %d; payload %s", k, n, ok, v, raw)
		}
	}
}

func TestScaleCapacityDefaultMaxRuns(t *testing.T) {
	t.Setenv(AgentMaxRunsEnv, "")
	h := &Handler{Home: filepath.Join(t.TempDir(), "missing")}
	t.Cleanup(func() { runQueues.Delete(h) })
	if c := h.Capacity(); c.MaxRuns != 10 || c.MaxHelpers != 256 || c.HelpersRunning != 0 {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestScaleLimitsRaised(t *testing.T) {
	if maxAgentsPerTask != 256 {
		t.Errorf("helpers per task = %d, want 256", maxAgentsPerTask)
	}
	if maxBufferedStream != 512 || maxPendingFrames <= maxBufferedStream {
		t.Errorf("stream buffer = %d (pending %d), want 512 with room for terminal frames", maxBufferedStream, maxPendingFrames)
	}
	if maxServers != 100 {
		t.Errorf("run context servers = %d, want 100", maxServers)
	}
}

// Contract 6.3: the run context lists up to 100 servers and says how many more there are.
func TestScaleRunContextHundredServers(t *testing.T) {
	var servers []ServerRef
	for i := 0; i < 120; i++ {
		servers = append(servers, ServerRef{ID: fmt.Sprintf("n%03d", i), Name: fmt.Sprintf("box%03d", i), Status: "online"})
	}
	out := runInstructions("", "", "n000", &RunContext{Servers: servers})
	if !strings.Contains(out, "box099 [n099") {
		t.Fatalf("server 100 missing")
	}
	if strings.Contains(out, "box100 [") {
		t.Fatalf("server 101 listed past the cap")
	}
	if !strings.Contains(out, "+20 more not listed") {
		t.Fatalf("overflow note missing: %s", out[len(out)-300:])
	}
}

func TestScaleFreeSlotsText(t *testing.T) {
	n := func(i int) *int { return &i }
	cases := map[string]*int{"": nil, ", full (new work queues)": n(0), ", 1 free slot": n(1), ", 7 free slots": n(7)}
	for want, in := range cases {
		if got := freeSlotsText(in); got != want {
			t.Errorf("freeSlotsText(%v) = %q, want %q", in, got, want)
		}
	}
}
