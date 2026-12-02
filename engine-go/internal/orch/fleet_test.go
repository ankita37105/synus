package orch

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// ---- fixtures ----

func (f *fakeLink) ranTask(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.frames {
		if s.typ == wire.FrameRun && strings.Contains(string(s.data), `"task_id":"`+id+`"`) {
			return true
		}
	}
	return false
}

func (f *fakeLink) stopFrames(node string) int { return len(f.of(node, wire.FrameStop)) }

// fleetEnv is an env with a fast fleet and a running cloud chat task as parent.
type fleetEnv struct {
	*env
	f      *Fleet
	parent contracts.Task
}

func newFleetEnv(t *testing.T) *fleetEnv {
	t.Helper()
	e := newEnv(t)
	f := e.o.Fleet()
	if f == nil {
		t.Fatal("store has no fleet support")
	}
	f.PollEvery = 5 * time.Millisecond
	f.ClaimWait = 400 * time.Millisecond
	f.StopGrace = 50 * time.Millisecond
	f.StartWait = time.Second
	fe := &fleetEnv{env: e, f: f}
	fe.parent = fe.cloudTask()
	return fe
}

func (e *fleetEnv) cloudTask() contracts.Task {
	e.t.Helper()
	th, err := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "fleet"})
	if err != nil {
		e.t.Fatal(err)
	}
	tk, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th.ID, NodeID: cloudNodeID, Title: "cloud",
		Status: contracts.TaskQueued, Mode: "fast", Model: "cloud-model"})
	if err != nil {
		e.t.Fatal(err)
	}
	running := contracts.TaskRunning
	if tk, err = e.st.UpdateTask(e.ctx, e.user, tk.ID, contracts.TaskPatch{Status: &running}); err != nil {
		e.t.Fatal(err)
	}
	return tk
}

func (e *fleetEnv) tag(n contracts.Node, role string, tags ...string) {
	e.t.Helper()
	if err := e.f.fs.SetNodeFleet(e.ctx, e.user, n.ID, contracts.NodeFleet{Tags: tags, Role: role}); err != nil {
		e.t.Fatal(err)
	}
}

type outcome struct{ status, errMsg, summary string }

// drive plays the nodes: every child whose run frame was sent gets the outcome
// decide returns ("" status = leave it running).
func (e *fleetEnv) drive(decide func(t contracts.Task) outcome) {
	e.t.Helper()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Millisecond):
			}
			ts, err := e.st.ListTasks(e.ctx, e.user, "")
			if err != nil {
				continue
			}
			for _, t := range ts {
				if t.ParentTaskID == "" || contracts.TaskTerminal(t.Status) || !e.link.ranTask(t.ID) {
					continue
				}
				oc := decide(t)
				if oc.status == "" {
					continue
				}
				running := contracts.TaskRunning
				_, _ = e.st.UpdateTask(e.ctx, e.user, t.ID, contracts.TaskPatch{Status: &running})
				if oc.summary != "" {
					_, _ = e.st.SetTaskSummary(e.ctx, e.user, t.ID, oc.summary)
				}
				now := time.Now().UTC()
				st, msg := oc.status, oc.errMsg
				done, err := e.st.UpdateTask(e.ctx, e.user, t.ID, contracts.TaskPatch{Status: &st, Error: &msg, FinishedAt: &now})
				if err == nil {
					e.o.TaskFinished(e.ctx, e.user, done)
				}
			}
		}
	}()
	e.t.Cleanup(func() { close(stop); wg.Wait() })
}

func laneByName(t *testing.T, out []contracts.FleetLaneOut, name string) contracts.FleetLaneOut {
	t.Helper()
	for _, l := range out {
		if l.Lane == name {
			return l
		}
	}
	t.Fatalf("no lane %q in %+v", name, out)
	return contracts.FleetLaneOut{}
}

// ---- fan-out and reassignment ----

func TestFleet_FanOutOneOfflineReassignedToSameTag(t *testing.T) {
	e := newFleetEnv(t)
	web1 := e.node("web-1", nodeOpt{cpu: 5})
	web2 := e.node("web-2", nodeOpt{offline: true, cpu: 5}) // named explicitly but offline
	web3 := e.node("web-3", nodeOpt{cpu: 50})
	other := e.node("db-1", nodeOpt{cpu: 1}) // lowest load but not tagged web
	e.tag(web1, "", "web", "eu")
	e.tag(web2, "", "web", "eu")
	e.tag(web3, "", "web")
	e.tag(other, "db")
	e.drive(func(t contracts.Task) outcome {
		return outcome{status: contracts.TaskDone, summary: "ok from " + t.NodeID}
	})

	planID, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{
		{Server: "web-1", Goal: "check orders"},
		{Server: "web-2", Goal: "check orders"},
		{Tag: "web", Goal: "check orders"},
	}, 3, true)
	if err != nil || planID == "" || len(out) != 3 {
		t.Fatalf("Run = %q %+v %v", planID, out, err)
	}
	for _, l := range out {
		if l.Status != contracts.TaskDone || l.Summary == "" {
			t.Fatalf("lane %+v", l)
		}
	}
	l2 := laneByName(t, out, "web-2")
	if l2.Attempt != 2 {
		t.Fatalf("offline lane attempt = %d, want 2 (%+v)", l2.Attempt, l2)
	}
	moved := e.task(l2.TaskID)
	if moved.NodeID == web2.ID || moved.NodeID == other.ID {
		t.Fatalf("lane moved to %s, want a same-tag online server", moved.NodeID)
	}
	// The failed first attempt is kept on the offline server's record.
	lanes, err := e.f.fs.ListPlanLanes(e.ctx, e.user, planID)
	if err != nil || len(lanes) != 3 {
		t.Fatalf("lanes %+v %v", lanes, err)
	}
	if p, _ := e.f.fs.GetPlan(e.ctx, e.user, planID); p.Status != contracts.PlanDone {
		t.Fatalf("plan status %q", p.Status)
	}
	// Every child hangs under the cloud task, in the same thread (so approvals land in the chat).
	for _, l := range out {
		c := e.task(l.TaskID)
		if c.ParentTaskID != e.parent.ID || c.ThreadID != e.parent.ThreadID {
			t.Fatalf("child %+v is not under the parent task/thread", c)
		}
	}
}

func TestFleet_ReassignOnlyOnceAndOnlyWhenServerLost(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{cpu: 1})
	b := e.node("b", nodeOpt{cpu: 2})
	c := e.node("c", nodeOpt{cpu: 3})
	for _, n := range []contracts.Node{a, b, c} {
		e.tag(n, "", "web")
	}
	var calls atomic.Int32
	e.drive(func(tk contracts.Task) outcome {
		calls.Add(1)
		return outcome{status: contracts.TaskFailed, errMsg: "server went offline"}
	})
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Tag: "web", Goal: "g"}}, 1, true)
	if err != nil || len(out) != 1 {
		t.Fatal(out, err)
	}
	if out[0].Status != contracts.TaskFailed || out[0].Attempt != 2 || calls.Load() != 2 {
		t.Fatalf("lost twice: %+v after %d runs (want failed at attempt 2 after exactly 2 runs)", out[0], calls.Load())
	}
}

// A provider failure (rate limit, concurrency limit) is retried on the same
// server after a backoff; the lane fails only when the retries are used up.
func TestFleet_ModelFailureIsRetriedThenFails(t *testing.T) {
	setHelperLimits(t, 6, []time.Duration{time.Millisecond, time.Millisecond})
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{cpu: 1})
	b := e.node("b", nodeOpt{cpu: 2})
	e.tag(a, "", "web")
	e.tag(b, "", "web")
	var calls atomic.Int32
	e.drive(func(tk contracts.Task) outcome {
		calls.Add(1)
		return outcome{status: contracts.TaskFailed, errMsg: "the model returned an error: rate limit"}
	})
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Tag: "web", Goal: "g"}}, 1, true)
	if err != nil || out[0].Status != contracts.TaskFailed || calls.Load() != 3 {
		t.Fatalf("%+v calls=%d err=%v (want failed after 1 run + 2 retries)", out, calls.Load(), err)
	}
	if !strings.Contains(out[0].Error, "rate limit") {
		t.Fatalf("error lost: %+v", out[0])
	}
}

func TestFleet_ModelFailureThenSuccess(t *testing.T) {
	setHelperLimits(t, 6, []time.Duration{time.Millisecond, time.Millisecond})
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{cpu: 1})
	e.tag(a, "", "web")
	var calls atomic.Int32
	e.drive(func(tk contracts.Task) outcome {
		if calls.Add(1) == 1 {
			return outcome{status: contracts.TaskFailed, errMsg: "HTTP 429: Concurrency limit exceeded for account, please retry later"}
		}
		return outcome{status: contracts.TaskDone, summary: "ok"}
	})
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Tag: "web", Goal: "g"}}, 1, true)
	if err != nil || out[0].Status != contracts.TaskDone || calls.Load() != 2 {
		t.Fatalf("%+v calls=%d err=%v", out, calls.Load(), err)
	}
}

func TestFleet_TagRoutingPrefersLeastLoadedAndSpreadsLanes(t *testing.T) {
	e := newFleetEnv(t)
	busy := e.node("busy", nodeOpt{cpu: 80})
	idle1 := e.node("idle-1", nodeOpt{cpu: 1})
	idle2 := e.node("idle-2", nodeOpt{cpu: 2})
	for _, n := range []contracts.Node{busy, idle1, idle2} {
		e.tag(n, "", "web")
	}
	e.drive(func(tk contracts.Task) outcome { return outcome{status: contracts.TaskDone} })
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{
		{Tag: "web", Goal: "g1", Label: "one"}, {Tag: "web", Goal: "g2", Label: "two"},
	}, 1, true) // sequential: the second lane still sees the first one's load only while it runs
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range out {
		n := e.task(l.TaskID).NodeID
		if n == busy.ID {
			t.Fatalf("lane %s went to the loaded server", l.Lane)
		}
	}
	// Parallel lanes spread across servers instead of piling on the best one.
	_, out, err = e.f.Run(e.ctx, e.cloudTask(), []contracts.FleetLaneIn{
		{Tag: "web", Goal: "g1", Label: "one"}, {Tag: "web", Goal: "g2", Label: "two"},
	}, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if e.task(out[0].TaskID).NodeID == e.task(out[1].TaskID).NodeID {
		t.Fatalf("both parallel lanes went to %s", e.task(out[0].TaskID).NodeID)
	}
}

func TestFleet_ListServers(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("alpha", nodeOpt{cpu: 10})
	off := e.node("beta", nodeOpt{offline: true})
	e.tag(a, "web", "eu", "shop")
	_ = off
	got, err := e.f.ListServers(e.ctx, e.user)
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	for _, s := range got {
		switch s.Name {
		case "alpha":
			if s.Status != "ready" || s.Role != "web" || len(s.Tags) != 2 || s.Load <= 0 || !s.AcceptsWork {
				t.Fatalf("alpha = %+v", s)
			}
		case "beta":
			if s.Status != "offline" || s.Tags == nil {
				t.Fatalf("beta = %+v", s)
			}
		}
	}
}

// ---- limits ----

func TestFleet_DepthAndLaneValidation(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{})
	e.tag(a, "", "web")
	// A parent already at MaxDelegationDepth cannot fan out.
	p := e.parent
	for i := 0; i < MaxDelegationDepth; i++ {
		c, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: p.ThreadID, NodeID: a.ID, Title: "d", Status: contracts.TaskRunning, ParentTaskID: p.ID, Mode: "fast"})
		if err != nil {
			t.Fatal(err)
		}
		p = c
	}
	if _, _, err := e.f.Run(e.ctx, p, []contracts.FleetLaneIn{{Tag: "web", Goal: "g"}}, 1, false); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("err = %v, want depth limit", err)
	}
	bad := [][]contracts.FleetLaneIn{
		nil,
		{{Goal: "g"}},                          // no target
		{{Server: "a", Tag: "web", Goal: "g"}}, // both
		{{Tag: "web", Goal: " "}},              // empty goal
		{{Tag: "web", Goal: "g", Resources: []string{strings.Repeat("x", 200)}}},
	}
	for i, lanes := range bad {
		if _, _, err := e.f.Run(e.ctx, e.parent, lanes, 1, false); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	many := make([]contracts.FleetLaneIn, MaxFleetLanes+1)
	for i := range many {
		many[i] = contracts.FleetLaneIn{Tag: "web", Goal: "g"}
	}
	if _, _, err := e.f.Run(e.ctx, e.parent, many, 1, false); err == nil {
		t.Fatal("too many lanes accepted")
	}
}

func TestFleet_ActiveChildLimitQueuesLanesNotErrors(t *testing.T) {
	e := newFleetEnv(t)
	var nodes []contracts.Node
	for _, n := range []string{"a", "b", "c", "d"} {
		nd := e.node(n, nodeOpt{})
		e.tag(nd, "", "web")
		nodes = append(nodes, nd)
	}
	// 12 lanes, at most 8 children alive at once (limit lowered for the test; it
	// is env-overridable): the rest start as slots free up.
	old := MaxActiveChildren
	MaxActiveChildren = 8
	t.Cleanup(func() { MaxActiveChildren = old })
	var live, peak atomic.Int32
	seen := sync.Map{}
	e.drive(func(tk contracts.Task) outcome {
		if _, ok := seen.LoadOrStore(tk.ID, true); !ok {
			n := live.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			go func() {
				time.Sleep(30 * time.Millisecond)
				live.Add(-1)
			}()
			return outcome{}
		}
		return outcome{status: contracts.TaskDone}
	})
	lanes := make([]contracts.FleetLaneIn, 12)
	for i := range lanes {
		lanes[i] = contracts.FleetLaneIn{Tag: "web", Goal: "g"}
	}
	_, out, err := e.f.Run(e.ctx, e.parent, lanes, 12, true)
	if err != nil || len(out) != 12 {
		t.Fatal(len(out), err)
	}
	for _, l := range out {
		if l.Status != contracts.TaskDone {
			t.Fatalf("lane %+v", l)
		}
	}
	if int(peak.Load()) > MaxActiveChildren {
		t.Fatalf("%d children active at once, limit %d", peak.Load(), MaxActiveChildren)
	}
	_ = nodes
}

func TestFleet_RespectsAcceptDelegationsToggle(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{})
	e.tag(a, "", "web")
	if _, err := e.o.SetAcceptDelegations(e.ctx, e.user, a.ID, false); err != nil {
		t.Fatal(err)
	}
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Server: "a", Goal: "g"}}, 1, true)
	if err != nil || out[0].Status != contracts.TaskFailed || !strings.Contains(out[0].Error, "accept delegations") {
		t.Fatalf("%+v %v", out, err)
	}
	// A tag lane skips the refusing server and reports that no server is ready.
	_, out, _ = e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Tag: "web", Goal: "g"}}, 1, true)
	if out[0].Status != contracts.TaskFailed || !strings.Contains(out[0].Error, "no ready server") {
		t.Fatalf("%+v", out)
	}
}

// ---- claims ----

func TestFleet_ClaimsExclusiveUnderRace(t *testing.T) {
	e := newFleetEnv(t)
	fs := e.f.fs
	now := time.Now()
	var winners atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			holder := "plan:p:lane" + string(rune('a'+i))
			held, err := fs.AcquireClaims(e.ctx, e.user, holder, "lane", "n", []string{"site:shop.example", "db:orders"}, now, now.Add(time.Minute))
			if err != nil {
				t.Error(err)
				return
			}
			if held == nil {
				winners.Add(1)
			} else if held.Resource == "" || held.Holder == holder {
				t.Errorf("bad conflict %+v", held)
			}
		}(i)
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("%d lanes got the same resources, want exactly 1", winners.Load())
	}
	cl, _ := fs.ListClaims(e.ctx, e.user, now)
	if len(cl) != 2 {
		t.Fatalf("claims = %+v", cl)
	}
}

func TestFleet_ClaimAllOrNothingExpiryHeartbeatSweep(t *testing.T) {
	e := newFleetEnv(t)
	fs := e.f.fs
	t0 := time.Now().Truncate(time.Second)
	if held, err := fs.AcquireClaims(e.ctx, e.user, "h1", "one", "n", []string{"a"}, t0, t0.Add(10*time.Second)); held != nil || err != nil {
		t.Fatal(held, err)
	}
	// h2 wants a (taken) and b (free): it gets neither.
	held, err := fs.AcquireClaims(e.ctx, e.user, "h2", "two", "n", []string{"b", "a"}, t0, t0.Add(10*time.Second))
	if err != nil || held == nil || held.Resource != "a" || held.Label != "one" {
		t.Fatalf("conflict = %+v %v", held, err)
	}
	if cl, _ := fs.ListClaims(e.ctx, e.user, t0); len(cl) != 1 {
		t.Fatalf("b leaked: %+v", cl)
	}
	// Re-acquiring your own claim is fine (reassignment keeps the lane's holder id).
	if held, _ := fs.AcquireClaims(e.ctx, e.user, "h1", "one", "n2", []string{"a"}, t0, t0.Add(10*time.Second)); held != nil {
		t.Fatal("own claim refused")
	}
	// Expiry: after the TTL h2 takes over without anyone releasing.
	if held, _ := fs.AcquireClaims(e.ctx, e.user, "h2", "two", "n", []string{"a"}, t0.Add(11*time.Second), t0.Add(30*time.Second)); held != nil {
		t.Fatalf("expired claim still blocks: %+v", held)
	}
	// Heartbeat extends only the holder's claims.
	if n, _ := fs.ExtendClaims(e.ctx, e.user, "h2", t0.Add(time.Hour)); n != 1 {
		t.Fatalf("extended %d", n)
	}
	if n, _ := fs.ExtendClaims(e.ctx, e.user, "nobody", t0.Add(time.Hour)); n != 0 {
		t.Fatal("extended a stranger's claim")
	}
	if held, _ := fs.AcquireClaims(e.ctx, e.user, "h3", "three", "n", []string{"a"}, t0.Add(time.Minute), t0.Add(2*time.Minute)); held == nil {
		t.Fatal("heartbeat did not keep the claim")
	}
	// Another user never conflicts.
	other := e.newUser("o@example.com")
	if held, _ := fs.AcquireClaims(e.ctx, other, "x", "x", "n", []string{"a"}, t0, t0.Add(time.Minute)); held != nil {
		t.Fatal("claims leaked across users")
	}
	// Startup sweep removes what expired; live claims stay.
	if _, err := fs.AcquireClaims(e.ctx, e.user, "h4", "four", "n", []string{"old"}, t0, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := fs.SweepClaims(e.ctx, t0.Add(5*time.Second)); err != nil || n != 1 {
		t.Fatalf("swept %d %v", n, err)
	}
	if n, _ := fs.ReleaseClaims(e.ctx, e.user, "h2"); n != 1 {
		t.Fatalf("released %d", n)
	}
}

func TestFleet_DBRoleIsExclusiveAndSecondLaneReportsBusy(t *testing.T) {
	e := newFleetEnv(t)
	db := e.node("db-1", nodeOpt{})
	e.tag(db, "db", "db")
	e.f.ClaimWait = 150 * time.Millisecond
	release := make(chan struct{})
	go func() { time.Sleep(500 * time.Millisecond); close(release) }()
	e.drive(func(tk contracts.Task) outcome {
		select {
		case <-release:
			return outcome{status: contracts.TaskDone, summary: "migrated"}
		default:
			return outcome{}
		}
	})
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{
		{Server: "db-1", Goal: "migrate", Label: "first"},
		{Server: "db-1", Goal: "vacuum", Label: "second"},
	}, 2, true)
	if err != nil || len(out) != 2 {
		t.Fatal(out, err)
	}
	done, busy := 0, 0
	for _, l := range out {
		switch {
		case l.Status == contracts.TaskDone:
			done++
		case l.Status == contracts.TaskFailed && strings.Contains(l.Error, "busy") && strings.Contains(l.Error, "server:"+db.ID):
			busy++
			if e.link.ranTask(l.TaskID) {
				t.Fatal("the busy lane was started")
			}
		}
	}
	if done != 1 || busy != 1 {
		t.Fatalf("done=%d busy=%d: %+v", done, busy, out)
	}
}

func TestFleet_BusyLaneIsReportedNotRunning(t *testing.T) {
	e := newFleetEnv(t)
	site := e.node("a", nodeOpt{})
	e.tag(site, "", "web")
	e.f.ClaimWait = 100 * time.Millisecond
	// Someone else (another plan) holds the resource.
	now := time.Now()
	if held, err := e.f.fs.AcquireClaims(e.ctx, e.user, "plan:other:lane", "other-lane", site.ID, []string{"site:shop.example"}, now, now.Add(time.Minute)); held != nil || err != nil {
		t.Fatal(held, err)
	}
	e.drive(func(tk contracts.Task) outcome { return outcome{status: contracts.TaskDone} })
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Server: "a", Goal: "g", Resources: []string{"Site:Shop.example"}}}, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	l := out[0]
	if l.Status != contracts.TaskFailed || !strings.Contains(l.Error, "busy") || !strings.Contains(l.Error, "other-lane") {
		t.Fatalf("lane = %+v", l)
	}
	if e.link.ranTask(l.TaskID) {
		t.Fatal("a busy lane must not be started")
	}
	// Once the holder lets go, the same request runs.
	_, _ = e.f.fs.ReleaseClaims(e.ctx, e.user, "plan:other:lane")
	_, out, _ = e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Server: "a", Goal: "g", Resources: []string{"site:shop.example"}}}, 1, true)
	if out[0].Status != contracts.TaskDone {
		t.Fatalf("after release: %+v", out[0])
	}
	if cl, _ := e.f.fs.ListClaims(e.ctx, e.user, time.Now()); len(cl) != 0 {
		t.Fatalf("claims left behind: %+v", cl)
	}
}

func TestFleet_LaneWaitsForClaimThenRuns(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	e.tag(a, "", "web")
	e.tag(b, "", "web")
	e.f.ClaimWait = 5 * time.Second
	var firstDone atomic.Bool
	order := make(chan string, 4)
	e.drive(func(tk contracts.Task) outcome {
		if tk.Title == "first" {
			if !firstDone.Load() {
				time.Sleep(60 * time.Millisecond)
				firstDone.Store(true)
				order <- "first-done"
			}
			return outcome{status: contracts.TaskDone}
		}
		if !firstDone.Load() {
			order <- "second-started-too-early"
		}
		return outcome{status: contracts.TaskDone}
	})
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{
		{Server: "a", Goal: "first", Label: "l1", Resources: []string{"site:x"}},
		{Server: "b", Goal: "second", Label: "l2", Resources: []string{"site:x"}},
	}, 2, true)
	if err != nil || out[0].Status != contracts.TaskDone || out[1].Status != contracts.TaskDone {
		t.Fatal(out, err)
	}
	close(order)
	for s := range order {
		if s == "second-started-too-early" {
			t.Fatal("lane 2 ran while lane 1 held the resource")
		}
	}
}

func TestFleet_ClaimsExpireWhenNobodyHeartbeats(t *testing.T) {
	e := newFleetEnv(t)
	now := time.Now()
	_, _ = e.f.fs.AcquireClaims(e.ctx, e.user, "dead-lane", "dead", "n", []string{"x"}, now.Add(-time.Hour), now.Add(-time.Minute))
	if n := e.f.SweepClaims(); n != 1 {
		t.Fatalf("startup sweep removed %d", n)
	}
}

// ---- stop / collect ----

func TestFleet_StopAndCollect(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{})
	e.tag(a, "", "web")
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Server: "a", Goal: "long job"}}, 1, false)
	if err != nil || len(out) != 1 || out[0].TaskID == "" {
		t.Fatalf("%+v %v", out, err)
	}
	id := out[0].TaskID
	got, err := e.f.Collect(e.ctx, e.user, []string{id}, "", false)
	if err != nil || got[0].Status == contracts.TaskDone {
		t.Fatalf("%+v %v", got, err)
	}
	st, err := e.f.Stop(e.ctx, e.user, id)
	if err != nil {
		t.Fatal(err)
	}
	_ = st
	if e.link.stopFrames(a.ID) == 0 {
		t.Fatal("no stop frame sent to the server")
	}
	// The node never confirms: the hub still ends the task after the grace period.
	eventually(t, "task stopped by the hub", func() bool { return e.task(id).Status == contracts.TaskStopped })
	got, err = e.f.Collect(e.ctx, e.user, []string{id}, "", true)
	if err != nil || got[0].Status != contracts.TaskStopped || got[0].Lane == "" {
		t.Fatalf("%+v %v", got, err)
	}
	// A stopped lane is not reassigned.
	e.o.Wait()
	if n := len(e.link.of(a.ID, wire.FrameRun)); n != 1 {
		t.Fatalf("%d runs after stop", n)
	}
	// Stop on something that is not a lane is refused.
	if _, err := e.f.Stop(e.ctx, e.user, e.parent.ID); err == nil {
		t.Fatal("stopped the parent chat task")
	}
}

func TestFleet_CollectSummaryIsCapped(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{})
	e.tag(a, "", "web")
	e.drive(func(tk contracts.Task) outcome {
		return outcome{status: contracts.TaskDone, summary: strings.Repeat("x", 10000)}
	})
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Server: "a", Goal: "g"}}, 1, true)
	if err != nil || len(out[0].Summary) > MaxSummaryChars {
		t.Fatalf("summary %d bytes, err %v", len(out[0].Summary), err)
	}
	got, _ := e.f.Collect(e.ctx, e.user, []string{out[0].TaskID}, "", true)
	if len(got[0].Summary) > MaxSummaryChars || got[0].Lane != "a" {
		t.Fatalf("%+v", got)
	}
}

func TestFleet_ParentStoppedStopsLanes(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("a", nodeOpt{})
	e.tag(a, "", "web")
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() {
		_, _, err := e.f.Run(ctx, e.parent, []contracts.FleetLaneIn{{Server: "a", Goal: "g"}}, 1, true)
		done <- err
	}()
	eventually(t, "lane started", func() bool { return len(e.link.of(a.ID, wire.FrameRun)) == 1 })
	cancel()
	if err := <-done; err == nil {
		t.Fatal("Run did not report the cancellation")
	}
	if e.link.stopFrames(a.ID) == 0 {
		t.Fatal("lane was left running")
	}
}

// ---- approvals ----

func TestFleet_ChildApprovalsLandInParentThreadWithLaneLabel(t *testing.T) {
	e := newFleetEnv(t)
	a := e.node("vps-3", nodeOpt{})
	e.tag(a, "", "web")
	_, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Server: "vps-3", Goal: "restart nginx"}}, 1, false)
	if err != nil || len(out) != 1 {
		t.Fatal(out, err)
	}
	child := e.task(out[0].TaskID)
	if child.ThreadID != e.parent.ThreadID {
		t.Fatal("child approvals would not reach the parent chat")
	}
	plan, label, attempt, ok := e.f.LaneOfTask(e.ctx, e.user, child.ID)
	if !ok || plan == "" || label != "vps-3" || attempt != 1 {
		t.Fatalf("LaneOfTask = %q %q %d %v", plan, label, attempt, ok)
	}
	if _, _, _, ok := e.f.LaneOfTask(e.ctx, e.user, e.parent.ID); ok {
		t.Fatal("the parent is not a lane")
	}
	// The hub announces the child task in the parent thread, carrying its node id.
	found := false
	for _, ev := range e.link.events {
		if ev.node == e.parent.ThreadID && ev.typ == wire.KindTaskUpdate {
			var tk struct {
				ID     string `json:"id"`
				NodeID string `json:"node_id"`
			}
			_ = json.Unmarshal(ev.data, &tk)
			found = found || (tk.ID == child.ID && tk.NodeID == a.ID)
		}
	}
	if !found {
		t.Fatal("no task_update for the child in the parent thread")
	}
}

// ---- delegation by tag (synus-delegate --target tag:web) ----

func TestDelegate_TagTarget(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{cpu: 1})
	web1 := e.node("web-1", nodeOpt{cpu: 50})
	web2 := e.node("web-2", nodeOpt{cpu: 5})
	fs := e.st.(contracts.FleetStore)
	for _, n := range []contracts.Node{web1, web2} {
		if err := fs.SetNodeFleet(e.ctx, e.user, n.ID, contracts.NodeFleet{Tags: []string{"web"}}); err != nil {
			t.Fatal(err)
		}
	}
	parent := e.running(a, "")
	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "deploy", Target: "tag:web"})
	if !r.ok || r.ack.NodeID != web2.ID {
		t.Fatalf("tag target = %+v, want the less loaded web server", r)
	}
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "x", Target: "tag:nope"}), "node_not_found")
	// A server that refuses delegations is skipped.
	if _, err := e.o.SetAcceptDelegations(e.ctx, e.user, web2.ID, false); err != nil {
		t.Fatal(err)
	}
	r = e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "deploy2", Target: "tag:web"})
	if !r.ok || r.ack.NodeID != web1.ID {
		t.Fatalf("after refusal = %+v", r)
	}
}

// A lane on an offline server with no tag fails before it ever has a task: the
// store has no row for it, so the hub remembers why, and Stop is a no-op
// instead of "no such lane".
func TestFleet_LaneThatNeverStartedStopsCleanly(t *testing.T) {
	e := newFleetEnv(t)
	e.node("vps1", nodeOpt{offline: true})
	planID, out, err := e.f.Run(e.ctx, e.parent, []contracts.FleetLaneIn{{Server: "vps1", Goal: "seo"}}, 1, true)
	if err != nil || len(out) != 1 || out[0].Status != contracts.TaskFailed || out[0].TaskID != "" {
		t.Fatalf("Run = %q %+v %v", planID, out, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for e.f.IsLive(planID) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if e.f.IsLive(planID) {
		t.Fatal("plan still live")
	}
	lanes, err := e.f.fs.ListPlanLanes(e.ctx, e.user, planID)
	if err != nil || len(lanes) != 1 || lanes[0].Status != "pending" {
		t.Fatalf("lanes %+v %v", lanes, err)
	}
	if why := e.f.LaneEnd(planID, lanes[0].Label); why == "" || strings.Contains(why, "hub restarted") {
		t.Fatalf("LaneEnd = %q, want the real reason", why)
	}
	if err := e.f.StopLane(e.ctx, e.user, planID, lanes[0].Label); err != nil {
		t.Fatalf("StopLane = %v", err)
	}
	if err := e.f.StopLane(e.ctx, e.user, planID, "nope"); err == nil {
		t.Fatal("unknown lane should still be an error")
	}
}
