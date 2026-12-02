package orch

// Fleet orchestration: the hub's cloud agent (and, through tag targets, the
// agents on the user's servers) work on many servers at once. A "plan" is one
// fan-out; each "lane" is one server's share of it and runs as a child task of
// the cloud chat task, so the delegation limits (depth 4, 64 active children by default),
// the per-server "accept delegations" switch and the existing result/approval
// plumbing all apply unchanged. HTTP surface: httpapi/fleet.go; agent tools: cloudagent/fleet_tools.go.
//
// Failure policy: a server that goes offline or loses its connection gets its
// lane reassigned ONCE to another server that shares a tag with it (attempt 2).
// A task that the model or the user ended (failed for any other reason, stopped)
// is reported, never retried.
//
// Claims keep two lanes from fighting over one resource (a database server, a
// site, a file). They always expire: lanes heartbeat while they run, a startup
// sweep and a periodic sweep delete what is left behind.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Fleet limits and timings (the durations are fields so tests can shorten them).
const (
	MaxFleetLanes        = 128
	MaxLaneResources     = 8
	MaxResourceChars     = 128
	MaxFleetParallel     = 128 // max_parallel clamp (also bounded by MaxActiveChildren)
	defaultFleetPoll     = time.Second
	defaultClaimTTL      = 90 * time.Second
	defaultClaimWait     = 2 * time.Minute
	defaultFleetWait     = 10 * time.Minute
	defaultStopGrace     = 15 * time.Second
	claimSweepEvery      = time.Minute
	maxFleetReassignment = 1
	// DefaultFleetStartWait is how long a no-wait run waits for lanes to get their task ids.
	defaultStartSettle = 3 * time.Second
)

// Fleet implements contracts.FleetAPI on top of an Orch.
type Fleet struct {
	o  *Orch
	fs contracts.FleetStore

	PollEvery  time.Duration
	ClaimTTL   time.Duration
	ClaimWait  time.Duration // how long a lane queues behind a claim before it reports busy
	WaitMax    time.Duration // longest a blocking tool call waits before returning "still running"
	StopGrace  time.Duration
	StartWait  time.Duration
	Now        func() time.Time
	VaultLabel func(ctx context.Context, userID, nodeID string) []string // optional; labels only

	mu       sync.Mutex
	inflight map[string]int      // node id -> lanes the fleet has assigned and not finished
	plans    map[string]*planRun // plan id -> live plan
	notes    map[string]string   // planID\x00label -> why the lane is waiting
	stopped  map[string]bool     // task id -> the user/agent stopped it (never reassign)
	// planID\x00label -> why a lane ended before it ever had a task (server offline,
	// no server with the tag). The store has no row for such a lane, so without
	// this it would read as "pending" forever. In memory only: after a restart
	// LaneEnd falls back to a generic reason.
	ended map[string]string
}

var _ contracts.FleetAPI = (*Fleet)(nil)

var (
	fleetsMu sync.Mutex
	fleets   = map[*Orch]*Fleet{}
)

// Fleet returns the orchestrator's fleet service, or nil when the store has no
// fleet support. The first call sweeps expired claims (startup) and starts the
// periodic sweep.
func (o *Orch) Fleet() *Fleet {
	fleetsMu.Lock()
	defer fleetsMu.Unlock()
	if f, ok := fleets[o]; ok {
		return f
	}
	fs, ok := o.st.(contracts.FleetStore)
	if !ok {
		fleets[o] = nil
		return nil
	}
	f := &Fleet{o: o, fs: fs, PollEvery: defaultFleetPoll, ClaimTTL: defaultClaimTTL, ClaimWait: defaultClaimWait,
		WaitMax: defaultFleetWait, StopGrace: defaultStopGrace, StartWait: defaultStartSettle, Now: time.Now,
		inflight: map[string]int{}, plans: map[string]*planRun{}, notes: map[string]string{}, stopped: map[string]bool{}, ended: map[string]string{}}
	fleets[o] = f
	f.SweepClaims()
	// Not tracked by o.wg: it only ends with the orchestrator context, and Wait() must return.
	go func() {
		t := time.NewTicker(claimSweepEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				f.SweepClaims()
			case <-o.ctx.Done():
				return
			}
		}
	}()
	return f
}

// SweepClaims deletes every expired claim; it returns how many.
func (f *Fleet) SweepClaims() int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	n, err := f.fs.SweepClaims(ctx, f.Now())
	if err != nil {
		log.Printf("orch: sweep claims: %v", err)
	}
	return n
}

// Store exposes the fleet store (HTTP handlers).
func (f *Fleet) Store() contracts.FleetStore { return f.fs }

// ---- list_servers ----

func serverStatus(reason string) string {
	switch reason {
	case wire.ReasonOffline:
		return "offline"
	case wire.ReasonInstalling:
		return "installing"
	case wire.ReasonUpdating:
		return "updating"
	case wire.ReasonAgentDown:
		return "agent_down"
	case wire.ReasonError:
		return "error"
	case wire.ReasonNoModelKey:
		return "no_model_key"
	}
	return "not_ready"
}

// ListServers describes the user's servers for the agent: routing metadata,
// readiness, load and capabilities. Nothing secret (no keys, no vault values).
func (f *Fleet) ListServers(ctx context.Context, userID string) ([]contracts.FleetServer, error) {
	nodes, err := f.o.st.ListNodes(ctx, userID)
	if err != nil {
		return nil, err
	}
	meta, err := f.fs.ListNodeFleet(ctx, userID)
	if err != nil {
		return nil, err
	}
	running, err := f.o.st.RunningTasksByNode(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.FleetServer, 0, len(nodes))
	for _, n := range nodes {
		m := meta[n.ID]
		s := contracts.FleetServer{ID: n.ID, Name: n.Name, Tags: m.Tags, Role: m.Role, Running: running[n.ID],
			Load: LoadScore(n.Resources, running[n.ID]), Caps: n.Caps, PVault: wire.HasCap(n.Caps, wire.CapPVault),
			AcceptsWork: AcceptsDelegations(n)}
		if s.Tags == nil {
			s.Tags = []string{}
		}
		switch code, reason, _ := f.o.readiness(n); {
		case code != "":
			s.Status = serverStatus(reason)
		case !Healthy(n.Resources):
			s.Status = "busy"
		default:
			s.Status = "ready"
			if _, serr := f.o.secretFor(ctx, ResolveIn{UserID: userID}, n); serr != nil && serr.NoServer != nil {
				s.Status = serverStatus(serr.NoServer.Reason)
			}
		}
		if f.VaultLabel != nil {
			s.VaultLabels = f.VaultLabel(ctx, userID, n.ID)
		}
		out = append(out, s)
	}
	return out, nil
}

// ---- running lanes ----

type planRun struct {
	id     string
	userID string
	cancel context.CancelFunc
	done   chan struct{}

	mu    sync.Mutex
	lanes []*laneRun
}

type laneRun struct {
	plan   *planRun
	label  string
	in     contracts.FleetLaneIn
	parent contracts.Task
	holder string
	cancel context.CancelFunc

	mu  sync.Mutex
	out contracts.FleetLaneOut
}

func (l *laneRun) set(fn func(*contracts.FleetLaneOut)) {
	l.mu.Lock()
	fn(&l.out)
	l.mu.Unlock()
}

func (l *laneRun) snapshot() contracts.FleetLaneOut {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out
}

func (f *Fleet) setNote(planID, label, note string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if note == "" {
		delete(f.notes, planID+"\x00"+label)
	} else {
		f.notes[planID+"\x00"+label] = note
	}
}

// maxEndedLanes bounds Fleet.ended (it is reset when it grows past this).
const maxEndedLanes = 4096

// IsLive reports whether the plan is still running in this hub process.
func (f *Fleet) IsLive(planID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.plans[planID]
	return ok
}

// LaneEnd is why a lane that never got a task ended. Only meaningful for a
// "pending" lane of a plan that is no longer live.
func (f *Fleet) LaneEnd(planID, label string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if why := f.ended[planID+"\x00"+label]; why != "" {
		return why
	}
	return "it never started (its server was offline or the hub restarted)"
}

// Note is why a lane is not running yet ("" = nothing to say).
func (f *Fleet) Note(planID, label string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.notes[planID+"\x00"+label]
}

func normTag(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "tag:"))
}

func normResources(in []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, r := range in {
		r = strings.ToLower(strings.Join(strings.Fields(r), " ")) // "site-label:Shop  Co" and "site-label:shop co" are one resource
		if rest, ok := strings.CutPrefix(r, "site-label:"); ok {
			r = "site-label:" + strings.TrimSpace(rest)
		}
		if r == "" {
			continue
		}
		if len(r) > MaxResourceChars {
			return nil, fmt.Errorf("resource %q is longer than %d characters", r[:24]+"...", MaxResourceChars)
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	if len(out) > MaxLaneResources {
		return nil, fmt.Errorf("a lane may declare at most %d resources", MaxLaneResources)
	}
	sort.Strings(out)
	return out, nil
}

// Run starts the lanes as children of the parent (cloud) task. See FleetAPI.
func (f *Fleet) Run(ctx context.Context, parent contracts.Task, lanes []contracts.FleetLaneIn, maxParallel int, wait bool) (string, []contracts.FleetLaneOut, error) {
	if len(lanes) == 0 || len(lanes) > MaxFleetLanes {
		return "", nil, fmt.Errorf("give between 1 and %d lanes", MaxFleetLanes)
	}
	if parent.UserID == "" || parent.ID == "" {
		return "", nil, errors.New("fleet runs need a running chat task")
	}
	depth, err := f.o.depthOf(ctx, parent)
	if err != nil {
		return "", nil, errors.New("could not check delegation depth")
	}
	if depth+1 > MaxDelegationDepth {
		return "", nil, fmt.Errorf("delegation depth limit (%d) reached", MaxDelegationDepth)
	}
	if maxParallel <= 0 || maxParallel > HelperParallel {
		maxParallel = HelperParallel // the per-run cap (SYNUS_HELPER_PARALLEL, default 6); extra lanes queue
	}
	if maxParallel > MaxFleetParallel {
		maxParallel = MaxFleetParallel
	}
	if maxParallel > MaxActiveChildren {
		maxParallel = MaxActiveChildren
	}

	labels := map[string]int{}
	var specs []contracts.LaneSpec
	var runs []*laneRun
	planID := newTaskID()
	for i := range lanes {
		in := lanes[i]
		in.Goal = strings.TrimSpace(in.Goal)
		if in.Goal == "" || len([]rune(in.Goal)) > MaxGoalChars {
			return "", nil, fmt.Errorf("lane %d: goal must be 1-%d characters", i+1, MaxGoalChars)
		}
		in.Server, in.Tag = strings.TrimSpace(in.Server), normTag(in.Tag)
		if (in.Server == "") == (in.Tag == "") {
			return "", nil, fmt.Errorf("lane %d: give exactly one of server or tag", i+1)
		}
		if in.Resources, err = normResources(in.Resources); err != nil {
			return "", nil, fmt.Errorf("lane %d: %w", i+1, err)
		}
		label := strings.TrimSpace(in.Label)
		if label == "" {
			label = in.Server
			if label == "" {
				label = in.Tag
			}
		}
		label = clip(label, 40)
		labels[label]++
		if n := labels[label]; n > 1 {
			label = fmt.Sprintf("%s-%d", label, n)
		}
		in.Label = label
		target := in.Server
		if target == "" {
			target = "tag:" + in.Tag
		}
		specs = append(specs, contracts.LaneSpec{Label: label, Target: target, Goal: clip(in.Goal, 200), Resources: in.Resources})
		runs = append(runs, &laneRun{label: label, in: in, parent: parent, holder: "plan:" + planID + ":" + label,
			out: contracts.FleetLaneOut{Lane: label, PlanID: planID, Status: "pending", Attempt: 0}})
	}
	plan, err := f.fs.CreatePlan(ctx, contracts.Plan{ID: planID, UserID: parent.UserID, ThreadID: parent.ThreadID, ParentTaskID: parent.ID,
		MaxParallel: maxParallel, Lanes: specs})
	if err != nil {
		return "", nil, errors.New("could not record the plan")
	}

	pctx, cancel := context.WithCancel(f.o.ctx)
	pr := &planRun{id: plan.ID, userID: parent.UserID, cancel: cancel, done: make(chan struct{}), lanes: runs}
	f.mu.Lock()
	f.plans[plan.ID] = pr
	f.mu.Unlock()
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for _, l := range runs {
		l.plan = pr
		lctx, lcancel := context.WithCancel(pctx)
		l.cancel = lcancel
		wg.Add(1)
		f.o.wg.Add(1)
		go func(l *laneRun) {
			defer f.o.wg.Done()
			defer wg.Done()
			defer l.cancel()
			select {
			case sem <- struct{}{}:
			case <-lctx.Done():
				l.set(func(o *contracts.FleetLaneOut) { o.Status, o.Note = contracts.TaskStopped, "stopped before it started" })
				return
			}
			defer func() { <-sem }()
			f.runLane(lctx, l)
		}(l)
	}
	f.o.wg.Add(1)
	go func() {
		defer f.o.wg.Done()
		wg.Wait()
		status := contracts.PlanDone
		for _, l := range runs {
			if l.snapshot().Status == contracts.TaskStopped {
				status = contracts.PlanStopped
			}
		}
		sctx, scancel := context.WithTimeout(context.WithoutCancel(f.o.ctx), 5*time.Second)
		_ = f.fs.SetPlanStatus(sctx, plan.UserID, plan.ID, status)
		scancel()
		cancel()
		f.mu.Lock()
		delete(f.plans, plan.ID)
		if len(f.ended) > maxEndedLanes {
			f.ended = map[string]string{}
		}
		for _, l := range runs {
			if o := l.snapshot(); o.TaskID == "" {
				why := orDefault(o.Error, o.Note)
				if o.Status == contracts.TaskStopped {
					why = "stopped before it started"
				}
				f.ended[plan.ID+"\x00"+l.label] = orDefault(why, "it never started")
			}
		}
		f.mu.Unlock()
		close(pr.done)
	}()

	if wait {
		select {
		case <-pr.done:
		case <-time.After(f.WaitMax):
		case <-ctx.Done():
			// The chat run was stopped: do not leave its lanes running.
			cancel()
			f.stopPlanTasks(plan.UserID, runs)
			<-pr.done
			return plan.ID, pr.snapshot(), ctx.Err()
		}
	} else {
		f.settle(ctx, pr)
	}
	return plan.ID, pr.snapshot(), nil
}

// settle waits briefly until every lane that can start has a task (or ended).
func (f *Fleet) settle(ctx context.Context, pr *planRun) {
	deadline := time.After(f.StartWait)
	tick := time.NewTicker(f.PollEvery / 4)
	defer tick.Stop()
	for {
		all := true
		for _, l := range pr.lanes {
			s := l.snapshot()
			if s.TaskID == "" && s.Status == "pending" {
				all = false
			}
		}
		if all {
			return
		}
		select {
		case <-tick.C:
		case <-deadline:
			return
		case <-ctx.Done():
			return
		case <-pr.done:
			return
		}
	}
}

func (p *planRun) snapshot() []contracts.FleetLaneOut {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]contracts.FleetLaneOut, len(p.lanes))
	for i, l := range p.lanes {
		out[i] = l.snapshot()
	}
	return out
}

// stopPlanTasks stops the started tasks of the lanes (best effort).
func (f *Fleet) stopPlanTasks(userID string, runs []*laneRun) {
	for _, l := range runs {
		l.cancel()
		if id := l.snapshot().TaskID; id != "" {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(f.o.ctx), 5*time.Second)
			_, _ = f.Stop(ctx, userID, id)
			cancel()
		}
	}
}

// nodeLost reports whether a failed task's error says the server (not the
// task) was the problem: the link dropped or the node restarted.
func nodeLost(msg string) bool {
	m := strings.ToLower(msg)
	for _, s := range []string{"went offline", "is offline", "disconnected before starting", "restarted and lost", "did not confirm starting"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

func laneFinal(t contracts.Task, grace time.Duration) (status, summary, errMsg string) {
	summary = t.Summary
	errMsg = t.Error
	if summary == "" {
		summary = t.Error
	}
	return t.Status, clip(summary, MaxSummaryChars), clip(errMsg, 600)
}

// runLane drives one lane: choose a server, take the claims, start the child,
// wait for it, and reassign once when the server was lost.
func (f *Fleet) runLane(ctx context.Context, l *laneRun) {
	userID := l.parent.UserID
	tried := map[string]bool{}
	var origTags []string
	var same *contracts.Node // set: run again on this server (the provider refused the model call)
	reassign, provRetries := 0, 0
	for attempt := 1; ; attempt++ {
		var node *contracts.Node
		var why string
		if same != nil {
			node, same = same, nil
			f.reserve(node.ID)
		} else {
			node, why = f.chooseNode(ctx, l, tried, origTags, reassign+1)
		}
		if node == nil {
			if ctx.Err() != nil {
				l.set(func(o *contracts.FleetLaneOut) { o.Status, o.Note = contracts.TaskStopped, "stopped" })
				return
			}
			l.set(func(o *contracts.FleetLaneOut) {
				o.Attempt = attempt
				o.Status, o.Error = contracts.TaskFailed, why
			})
			return
		}
		tried[node.ID] = true
		if attempt == 1 {
			if m, err := f.fs.GetNodeFleet(ctx, userID, node.ID); err == nil {
				origTags = m.Tags
			}
		}
		lost, _ := f.runAttempt(ctx, l, *node, attempt)
		if ctx.Err() != nil {
			return
		}
		if !lost {
			// The model provider refused the helper (concurrency limit, 429,
			// overload): wait and run it again; fail only when retries are used up.
			out := l.snapshot()
			if out.Status == contracts.TaskFailed && ModelFailure(out.Error) && provRetries < len(helperRetryDelays) {
				wait := helperRetryWait(out.Error, provRetries)
				provRetries++
				l.set(func(o *contracts.FleetLaneOut) {
					o.Note = fmt.Sprintf("the model provider is busy; trying again in %ds (try %d of %d)", int(wait.Seconds()), provRetries, len(helperRetryDelays))
				})
				select {
				case <-time.After(wait):
				case <-ctx.Done():
					return
				}
				n := *node
				same = &n
				continue
			}
			return
		}
		if reassign >= maxFleetReassignment {
			return
		}
		reassign++
		l.set(func(o *contracts.FleetLaneOut) {
			o.Note = "server " + node.Name + " was lost; moving to another server"
		})
	}
}

// chooseNode picks the server for an attempt. Attempt 1 uses the named server
// or the best ready server with the tag; a reassignment uses the best ready
// server that shares a tag with the lane (or with the lost server), never one
// already tried.
func (f *Fleet) chooseNode(ctx context.Context, l *laneRun, tried map[string]bool, origTags []string, attempt int) (*contracts.Node, string) {
	userID := l.parent.UserID
	nodes, err := f.o.st.ListNodes(ctx, userID)
	if err != nil {
		return nil, "could not load servers"
	}
	meta, err := f.fs.ListNodeFleet(ctx, userID)
	if err != nil {
		return nil, "could not load server tags"
	}
	if attempt == 1 && l.in.Server != "" {
		for i := range nodes {
			if nodes[i].ID == l.in.Server || strings.EqualFold(nodes[i].Name, l.in.Server) {
				f.reserve(nodes[i].ID)
				return &nodes[i], ""
			}
		}
		names := make([]string, 0, len(nodes))
		for _, n := range nodes {
			names = append(names, n.Name)
		}
		return nil, fmt.Sprintf("no server named %q (your servers: %s)", l.in.Server, strings.Join(names, ", "))
	}
	wanted := []string{}
	if l.in.Tag != "" {
		wanted = []string{l.in.Tag}
	} else {
		wanted = origTags
	}
	if len(wanted) == 0 {
		return nil, "the server was lost and it has no tag to find a replacement by"
	}
	running, _ := f.o.st.RunningTasksByNode(ctx, userID)
	// Scoring and reserving are one step, so lanes choosing at the same time spread out.
	f.mu.Lock()
	defer f.mu.Unlock()
	inflight := f.inflight
	var best *contracts.Node
	bestScore := 0.0
	for i := range nodes {
		n := nodes[i]
		if tried[n.ID] {
			continue
		}
		m := meta[n.ID]
		match := false
		for _, t := range wanted {
			match = match || m.HasTag(t)
		}
		if !match || !AcceptsDelegations(n) {
			continue
		}
		if code, _, _ := f.o.readiness(n); code != "" || !Healthy(n.Resources) {
			continue
		}
		sc := LoadScore(n.Resources, running[n.ID]) + float64(inflight[n.ID])*runningWeight
		if best == nil || sc < bestScore {
			nn := n
			best, bestScore = &nn, sc
		}
	}
	if best == nil {
		return nil, fmt.Sprintf("no ready server with tag %q", strings.Join(wanted, "/"))
	}
	f.inflight[best.ID]++
	return best, ""
}

// laneResources are the lane's declared resources plus the default exclusive
// claim on a database server.
func (f *Fleet) laneResources(ctx context.Context, l *laneRun, node contracts.Node) []string {
	res := append([]string(nil), l.in.Resources...)
	m, _ := f.fs.GetNodeFleet(ctx, l.parent.UserID, node.ID)
	if m.HasTag("db") || l.in.Tag == "db" {
		res = append(res, "server:"+node.ID)
	}
	sort.Strings(res)
	out := res[:0]
	for i, r := range res {
		if i == 0 || r != res[i-1] {
			out = append(out, r)
		}
	}
	return out
}

func (f *Fleet) hold(ctx context.Context, userID string, l *laneRun) {
	ex := f.Now().Add(f.ClaimTTL)
	if _, err := f.fs.ExtendClaims(ctx, userID, l.holder, ex); err != nil {
		log.Printf("orch: extend claims %s: %v", l.holder, err)
	}
}

// runAttempt runs one attempt on node. lost = the failure was the server's
// (reassignable); finished = the lane reached a final state.
func (f *Fleet) runAttempt(ctx context.Context, l *laneRun, node contracts.Node, attempt int) (lost, finished bool) {
	userID := l.parent.UserID
	// chooseNode already counted this lane against the server (inflight)
	defer func() {
		f.mu.Lock()
		if f.inflight[node.ID]--; f.inflight[node.ID] <= 0 {
			delete(f.inflight, node.ID)
		}
		f.mu.Unlock()
	}()
	bg := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.WithoutCancel(f.o.ctx), 10*time.Second)
	}
	fail := func(status, msg string) {
		l.set(func(o *contracts.FleetLaneOut) {
			o.Attempt, o.Status, o.Error, o.Server = attempt, status, msg, node.Name
		})
	}

	// 1. the child task (queued; it does not run until the claims are ours)
	parent := l.parent
	if parent.Model == "" || strings.EqualFold(parent.Model, autoNodeID) || parent.NodeID == cloudNodeID {
		// A cloud chat's model name is not a server model: the server's key supplies its default.
		parent.ModelSecretID, parent.Model = "", ""
	}
	var child contracts.Task
	waitUntil := f.Now().Add(f.ClaimWait)
	for {
		f.o.delegateMu.Lock()
		c, cerr := f.o.createChild(ctx, userID, parent, l.in.Goal, node.ID, "")
		f.o.delegateMu.Unlock()
		if cerr == nil {
			child = c
			break
		}
		switch {
		case cerr.Code == "too_many_children" && f.Now().Before(waitUntil):
			l.set(func(o *contracts.FleetLaneOut) { o.Server, o.Note = node.Name, "waiting for a free delegation slot" })
			if !f.sleep(ctx) {
				return false, true
			}
			continue
		case cerr.Code == "node_offline" || cerr.Code == "node_not_ready" || cerr.Code == wire.CodeNoServerReady:
			fail(contracts.TaskFailed, cerr.Message)
			return true, false
		}
		fail(contracts.TaskFailed, cerr.Message)
		return false, true
	}
	if child.Model == "" {
		if sec, err := f.o.st.GetSecret(ctx, userID, child.ModelSecretID); err == nil {
			m := DefaultModel(sec)
			if _, err := f.o.st.UpdateTask(ctx, userID, child.ID, contracts.TaskPatch{Model: &m}); err == nil {
				child.Model = m
			}
		}
	}
	if err := f.fs.TagTask(ctx, userID, child.ID, l.plan.id, l.label, attempt); err != nil {
		log.Printf("orch: tag task %s: %v", child.ID, err)
	}
	l.set(func(o *contracts.FleetLaneOut) {
		o.TaskID, o.Server, o.Attempt, o.Status, o.Error, o.Note = child.ID, node.Name, attempt, contracts.TaskQueued, "", ""
	})
	f.o.link.Emit(ctx, userID, child.ThreadID, wire.KindTaskUpdate, wire.TaskOf(child))

	// 2. claims: queue behind a conflicting lane, report busy when it takes too long
	resources := f.laneResources(ctx, l, node)
	defer func() {
		rctx, cancel := bg()
		defer cancel()
		_, _ = f.fs.ReleaseClaims(rctx, userID, l.holder)
		f.setNote(l.plan.id, l.label, "")
	}()
	if len(resources) > 0 {
		deadline := f.Now().Add(f.ClaimWait)
		for {
			now := f.Now()
			held, err := f.fs.AcquireClaims(ctx, userID, l.holder, l.label, node.ID, resources, now, now.Add(f.ClaimTTL))
			if err != nil {
				if ctx.Err() == nil {
					f.failChild(child, "could not take the lane's resources")
					fail(contracts.TaskFailed, "could not take the lane's resources")
				} else {
					f.failChild(child, "stopped")
				}
				return false, true
			}
			if held == nil {
				f.setNote(l.plan.id, l.label, "")
				break
			}
			note := fmt.Sprintf("waiting for %s (held by %s)", held.Resource, orDefault(held.Label, "another lane"))
			f.setNote(l.plan.id, l.label, note)
			l.set(func(o *contracts.FleetLaneOut) { o.Note = note })
			if !f.Now().Before(deadline) {
				msg := "busy: " + held.Resource + " is in use by " + orDefault(held.Label, "another lane")
				f.failChild(child, msg)
				fail(contracts.TaskFailed, msg)
				return false, true
			}
			if !f.sleep(ctx) {
				f.stopUnlaunched(child)
				l.set(func(o *contracts.FleetLaneOut) { o.Status, o.Note = contracts.TaskStopped, "stopped" })
				return false, true
			}
		}
		l.set(func(o *contracts.FleetLaneOut) { o.Note = "" })
	}
	if ctx.Err() != nil {
		f.stopUnlaunched(child)
		l.set(func(o *contracts.FleetLaneOut) { o.Status, o.Note = contracts.TaskStopped, "stopped" })
		return false, true
	}

	// 3. start it (unless it was stopped while it waited for its claims)
	if cur, err := f.o.st.GetTask(ctx, userID, child.ID); err == nil && contracts.TaskTerminal(cur.Status) {
		l.set(func(o *contracts.FleetLaneOut) { o.Status, o.Note = cur.Status, "" })
		return false, true
	}
	waiting, err := f.o.launchHelper(ctx, child)
	if err != nil {
		cur, gerr := f.o.st.GetTask(ctx, userID, child.ID)
		msg := failMessage(err)
		if gerr == nil && cur.Error != "" {
			msg = cur.Error
		}
		fail(contracts.TaskFailed, clip(msg, 600))
		return errors.Is(err, linkhub.ErrOffline) || nodeLost(msg), false
	}
	if waiting {
		l.set(func(o *contracts.FleetLaneOut) { o.Note = WaitingNote })
	} else {
		l.set(func(o *contracts.FleetLaneOut) { o.Status = contracts.TaskRunning })
	}

	// 4. wait for the end, keeping the claims alive
	for {
		t, err := f.o.st.GetTask(ctx, userID, child.ID)
		if ctx.Err() != nil {
			f.mu.Lock()
			f.stopped[child.ID] = true
			f.mu.Unlock()
			sctx, cancel := bg()
			_, _ = f.Stop(sctx, userID, child.ID)
			cancel()
			l.set(func(o *contracts.FleetLaneOut) { o.Status, o.Note = contracts.TaskStopped, "stopped" })
			return false, true
		}
		if err == nil {
			l.set(func(o *contracts.FleetLaneOut) {
				if !contracts.TaskTerminal(t.Status) {
					o.Status = t.Status
					if t.Status != contracts.TaskQueued && o.Note == WaitingNote {
						o.Note = ""
					}
				}
			})
			if contracts.TaskTerminal(t.Status) {
				t = f.awaitSummary(ctx, t)
				status, summary, errMsg := laneFinal(t, 0)
				f.mu.Lock()
				wasStopped := f.stopped[child.ID]
				delete(f.stopped, child.ID)
				f.mu.Unlock()
				l.set(func(o *contracts.FleetLaneOut) { o.Status, o.Summary, o.Error = status, summary, errMsg })
				if status == contracts.TaskFailed && !wasStopped && nodeLost(t.Error) {
					return true, false
				}
				return false, true
			}
		} else if errors.Is(err, contracts.ErrNotFound) {
			fail(contracts.TaskFailed, "the task disappeared")
			return false, true
		}
		f.hold(ctx, userID, l)
		f.sleep(ctx)
	}
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func (f *Fleet) sleep(ctx context.Context) bool {
	select {
	case <-time.After(f.PollEvery):
		return true
	case <-ctx.Done():
		return false
	}
}

// awaitSummary gives a task that just finished a moment to deliver its summary.
func (f *Fleet) awaitSummary(ctx context.Context, t contracts.Task) contracts.Task {
	if t.Summary != "" || t.Status != contracts.TaskDone || f.o.SummaryGrace <= 0 {
		return t
	}
	deadline := time.Now().Add(f.o.SummaryGrace)
	for time.Now().Before(deadline) {
		select {
		case <-time.After(f.PollEvery / 2):
		case <-ctx.Done():
			return t
		}
		if cur, err := f.o.st.GetTask(ctx, t.UserID, t.ID); err == nil && cur.Summary != "" {
			return cur
		}
	}
	return t
}

// failChild ends a child that never started.
func (f *Fleet) failChild(child contracts.Task, msg string) {
	f.o.Fail(child.UserID, child, msg)
}

// stopUnlaunched marks a child that never started as stopped.
func (f *Fleet) stopUnlaunched(child contracts.Task) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(f.o.ctx), 5*time.Second)
	defer cancel()
	st, now := contracts.TaskStopped, time.Now().UTC()
	if t, err := f.o.st.UpdateTask(ctx, child.UserID, child.ID, contracts.TaskPatch{Status: &st, FinishedAt: &now, IfStatus: strPtr(contracts.TaskQueued)}); err == nil {
		f.o.link.Emit(ctx, t.UserID, t.ThreadID, wire.KindTaskUpdate, wire.TaskOf(t))
	}
}

func strPtr(s string) *string { return &s }

// ---- collect / stop ----

func laneOutOf(t contracts.Task, label, planID string, attempt int, server string) contracts.FleetLaneOut {
	out := contracts.FleetLaneOut{TaskID: t.ID, PlanID: planID, Lane: label, Server: server, Status: t.Status, Attempt: attempt}
	if contracts.TaskTerminal(t.Status) {
		_, out.Summary, out.Error = laneFinal(t, 0)
	}
	return out
}

// Collect reports the lanes named by task ids and/or a plan id. With wait it
// blocks until they are all final (or the wait cap).
func (f *Fleet) Collect(ctx context.Context, userID string, taskIDs []string, planID string, wait bool) ([]contracts.FleetLaneOut, error) {
	if len(taskIDs) == 0 && planID == "" {
		return nil, errors.New("give task_ids or plan_id")
	}
	if len(taskIDs) > 3*MaxFleetLanes {
		return nil, errors.New("too many task ids")
	}
	deadline := time.Now().Add(f.WaitMax)
	for {
		out, final, err := f.collectOnce(ctx, userID, taskIDs, planID)
		if err != nil {
			return nil, err
		}
		if !wait || final || !time.Now().Before(deadline) {
			return out, nil
		}
		if !f.sleep(ctx) {
			return out, ctx.Err()
		}
	}
}

func (f *Fleet) collectOnce(ctx context.Context, userID string, taskIDs []string, planID string) ([]contracts.FleetLaneOut, bool, error) {
	nodeName := map[string]string{}
	if ns, err := f.o.st.ListNodes(ctx, userID); err == nil {
		for _, n := range ns {
			nodeName[n.ID] = n.Name
		}
	}
	var out []contracts.FleetLaneOut
	final := true
	seen := map[string]bool{}
	add := func(o contracts.FleetLaneOut) {
		if o.TaskID != "" {
			if seen[o.TaskID] {
				return
			}
			seen[o.TaskID] = true
		}
		out = append(out, o)
		if !contracts.TaskTerminal(o.Status) {
			final = false
		}
	}
	if planID != "" {
		lanes, err := f.fs.ListPlanLanes(ctx, userID, planID)
		if err != nil {
			if errors.Is(err, contracts.ErrNotFound) {
				return nil, false, errors.New("no such plan")
			}
			return nil, false, err
		}
		f.mu.Lock()
		_, live := f.plans[planID]
		f.mu.Unlock()
		for _, l := range lanes {
			o := contracts.FleetLaneOut{TaskID: l.TaskID, PlanID: planID, Lane: l.Label, Server: nodeName[l.NodeID], Status: l.Status, Attempt: l.Attempt,
				Summary: clip(orDefault(l.Summary, l.Error), MaxSummaryChars), Error: clip(l.Error, 600), Note: f.Note(planID, l.Label)}
			if !contracts.TaskTerminal(l.Status) {
				o.Summary, o.Error = "", ""
				if l.Status == "pending" && !live {
					o.Status, o.Error = contracts.TaskFailed, "the hub restarted before this lane started"
				}
			}
			add(o)
		}
	}
	for _, id := range taskIDs {
		t, err := f.o.st.GetTask(ctx, userID, strings.TrimSpace(id))
		if err != nil {
			add(contracts.FleetLaneOut{TaskID: id, Lane: "?", Status: contracts.TaskFailed, Error: "no such task"})
			continue
		}
		pid, label, attempt, _ := f.fs.GetTaskLane(ctx, userID, t.ID)
		if label == "" {
			label = nodeName[t.NodeID]
		}
		t = f.awaitSummaryOnce(t)
		add(laneOutOf(t, label, pid, attempt, nodeName[t.NodeID]))
	}
	return out, final, nil
}

func (f *Fleet) awaitSummaryOnce(t contracts.Task) contracts.Task { return t }

// Stop stops one lane's task. A lane that has not started yet is stopped before
// it does. The task is never reassigned.
func (f *Fleet) Stop(ctx context.Context, userID, taskID string) (contracts.FleetLaneOut, error) {
	t, err := f.o.st.GetTask(ctx, userID, taskID)
	if err != nil {
		return contracts.FleetLaneOut{}, errors.New("no such task")
	}
	pid, label, attempt, lerr := f.fs.GetTaskLane(ctx, userID, t.ID)
	if lerr != nil && t.ParentTaskID == "" {
		return contracts.FleetLaneOut{}, errors.New("only tasks started with run_on_server(s) can be stopped here")
	}
	if contracts.TaskTerminal(t.Status) {
		return laneOutOf(t, label, pid, attempt, ""), nil
	}
	f.mu.Lock()
	f.stopped[t.ID] = true
	f.mu.Unlock()
	// A child still queued may be waiting for a claim and never reached its
	// server; compare-and-set it to stopped. A task that already started is
	// asked to stop through its server below.
	if t.Status == contracts.TaskQueued {
		if ok, err := f.stopIfQueued(ctx, t); err == nil && ok {
			t, _ = f.o.st.GetTask(ctx, userID, t.ID)
			_ = f.o.link.Send(ctx, t.NodeID, wire.FrameStop, wire.StopData{TaskID: t.ID}) // in case it was already sent
			return laneOutOf(t, label, pid, attempt, ""), nil
		}
	}
	_ = f.o.link.Send(ctx, t.NodeID, wire.FrameStop, wire.StopData{TaskID: t.ID})
	// A node that never confirms must not leave the task running forever.
	f.o.wg.Add(1)
	go func() {
		defer f.o.wg.Done()
		select {
		case <-time.After(f.StopGrace):
		case <-f.o.ctx.Done():
			return
		}
		c, cancel := context.WithTimeout(context.WithoutCancel(f.o.ctx), 5*time.Second)
		defer cancel()
		cur, err := f.o.st.GetTask(c, userID, t.ID)
		if err != nil || contracts.TaskTerminal(cur.Status) {
			return
		}
		st, now := contracts.TaskStopped, time.Now().UTC()
		if nt, err := f.o.st.UpdateTask(c, userID, t.ID, contracts.TaskPatch{Status: &st, FinishedAt: &now}); err == nil {
			f.o.link.Emit(c, userID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
		}
	}()
	t, _ = f.o.st.GetTask(ctx, userID, t.ID)
	return laneOutOf(t, label, pid, attempt, ""), nil
}

// stopIfQueued stops a queued child (compare-and-set, so a task that already
// started is not touched). It reports whether it did.
func (f *Fleet) stopIfQueued(ctx context.Context, t contracts.Task) (bool, error) {
	st, now := contracts.TaskStopped, time.Now().UTC()
	nt, err := f.o.st.UpdateTask(ctx, t.UserID, t.ID, contracts.TaskPatch{Status: &st, FinishedAt: &now, IfStatus: strPtr(contracts.TaskQueued)})
	if errors.Is(err, contracts.ErrInvalidTransition) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	f.o.link.Emit(ctx, nt.UserID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
	return true, nil
}

// StopLane stops a lane by plan and label, including one still waiting for a slot.
func (f *Fleet) StopLane(ctx context.Context, userID, planID, label string) error {
	f.mu.Lock()
	pr := f.plans[planID]
	f.mu.Unlock()
	if pr == nil || pr.userID != userID {
		lanes, err := f.fs.ListPlanLanes(ctx, userID, planID)
		if err != nil {
			return errors.New("no such plan")
		}
		for _, l := range lanes {
			if l.Label != label {
				continue
			}
			if l.TaskID != "" {
				_, err := f.Stop(ctx, userID, l.TaskID)
				return err
			}
			// a lane that ended before it had a task: nothing is running, so
			// "stop" has already happened
			return nil
		}
		return errors.New("no such lane")
	}
	for _, l := range pr.lanes {
		if l.label != label {
			continue
		}
		if id := l.snapshot().TaskID; id != "" {
			_, err := f.Stop(ctx, userID, id)
			l.cancel()
			return err
		}
		l.cancel()
		return nil
	}
	return errors.New("no such lane")
}

// StopPlan stops every lane of a plan.
func (f *Fleet) StopPlan(ctx context.Context, userID, planID string) error {
	lanes, err := f.fs.ListPlanLanes(ctx, userID, planID)
	if err != nil {
		return errors.New("no such plan")
	}
	for _, l := range lanes {
		if !contracts.TaskTerminal(l.Status) {
			_ = f.StopLane(ctx, userID, planID, l.Label)
		}
	}
	return nil
}

// LaneOfTask names the plan, lane and attempt a task belongs to (for labelling
// approvals that come from it). ok is false for tasks that are not lanes.
func (f *Fleet) LaneOfTask(ctx context.Context, userID, taskID string) (planID, label string, attempt int, ok bool) {
	planID, label, attempt, err := f.fs.GetTaskLane(ctx, userID, taskID)
	return planID, label, attempt, err == nil
}

// ---- tag targets for delegations from servers (synus-delegate --target tag:web) ----

// PickByTag returns the best ready server with the tag (or role) for a
// delegation, skipping servers that refuse delegations and the ones in skip.
func (o *Orch) PickByTag(ctx context.Context, userID, tag string, skip func(contracts.Node) bool) (string, *Error) {
	f := o.Fleet()
	if f == nil {
		return "", errf(http.StatusConflict, "no_server_available", "tag targets are not available on this hub")
	}
	tag = normTag(tag)
	if tag == "" {
		return "", errf(http.StatusBadRequest, "invalid_request", "empty tag")
	}
	nodes, err := o.st.ListNodes(ctx, userID)
	if err != nil {
		return "", errf(http.StatusInternalServerError, "internal", "could not load servers")
	}
	meta, err := f.fs.ListNodeFleet(ctx, userID)
	if err != nil {
		return "", errf(http.StatusInternalServerError, "internal", "could not load server tags")
	}
	running, _ := o.st.RunningTasksByNode(ctx, userID)
	f.mu.Lock()
	inflight := map[string]int{}
	for k, v := range f.inflight {
		inflight[k] = v
	}
	f.mu.Unlock()
	best, bestScore, any := "", 0.0, false
	for _, n := range nodes {
		if !meta[n.ID].HasTag(tag) {
			continue
		}
		any = true
		if (skip != nil && skip(n)) || !AcceptsDelegations(n) {
			continue
		}
		if code, _, _ := o.readiness(n); code != "" || !Healthy(n.Resources) {
			continue
		}
		sc := LoadScore(n.Resources, running[n.ID]) + float64(inflight[n.ID])*runningWeight
		if best == "" || sc < bestScore {
			best, bestScore = n.ID, sc
		}
	}
	if best == "" {
		if !any {
			return "", errf(http.StatusNotFound, "node_not_found", "no server has the tag "+tag)
		}
		return "", errf(http.StatusConflict, "no_server_available", "no ready server with the tag "+tag)
	}
	return best, nil
}

func (f *Fleet) nodeHasTag(ctx context.Context, userID, nodeID, tag string) bool {
	m, err := f.fs.GetNodeFleet(ctx, userID, nodeID)
	return err == nil && m.HasTag(normTag(tag))
}

// reserve counts a lane against a server until runAttempt ends.
func (f *Fleet) reserve(nodeID string) {
	f.mu.Lock()
	f.inflight[nodeID]++
	f.mu.Unlock()
}
