package updates

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Components a node can update.
const (
	ComponentAgent = "agent"
	ComponentLink  = "link"
)

const (
	// MaxConcurrent is how many nodes may update at the same time.
	MaxConcurrent = 5
	// NodeAgentUpdateBudget mirrors link/internal/update.AgentUpdateBudget (60 minutes):
	// the longest a node may take for one agent update (download, extract, uv sync,
	// smoke test, restart, health checks and a possible rollback). The link is a
	// separate Go module, so the value is copied here; keep the two in step.
	NodeAgentUpdateBudget = 60 * time.Minute
	// UpdateTimeoutMargin leaves room for the frame round trip and the node's own
	// rollback report after its budget ran out, so the node's real outcome arrives first.
	UpdateTimeoutMargin = 15 * time.Minute
	// DefaultTimeout bounds how long a node holds an update slot. It must be at least
	// the node's budget: a shorter hub timeout marks a still-running (often successful)
	// install as failed and frees the slot while the node is still busy.
	DefaultTimeout = NodeAgentUpdateBudget + UpdateTimeoutMargin
	// DefaultRecheck is how often the scheduler re-reads the manifest.
	DefaultRecheck = 10 * time.Minute
	// DefaultBusyRetry is how often updates deferred by a busy node are retried.
	DefaultBusyRetry = 30 * time.Second
)

// CodePreviouslyFailed is the link's ack code for a version that already failed on the node.
const CodePreviouslyFailed = "version_failed_before"

// Link is the part of the link hub the scheduler needs.
type Link interface {
	IsOnline(nodeID string) bool
	RequestAsync(nodeID, typ string, data any, timeout time.Duration, done func(linkhub.Ack, error)) error
	EmitNodeStatus(ctx context.Context, userID, nodeID, phase, logLine string)
}

// NodeStore is the part of the store the scheduler needs. A store that also
// implements NodeGetter lets Hello seed the failure memory from the node row
// (node.update_failed, which the link hub stores from hello's update_failed).
type NodeStore interface {
	UpdateNode(ctx context.Context, userID, nodeID string, p contracts.NodePatch) (contracts.Node, error)
}

// NodeGetter is the optional read side of NodeStore.
type NodeGetter interface {
	GetNode(ctx context.Context, userID, nodeID string) (contracts.Node, error)
}

// Busy reports whether a node is running work that an update would interrupt
// (an active chat run or task). Updates for a busy node stay queued and are
// retried every BusyRetry. It is called with the scheduler's lock held, so it
// must be fast and must not call back into the Scheduler.
type Busy interface {
	Busy(nodeID string) bool
}

// BusyFunc adapts a function to Busy.
type BusyFunc func(nodeID string) bool

// Busy implements Busy.
func (f BusyFunc) Busy(nodeID string) bool { return f(nodeID) }

// AutoUpdate reports a user's "update my servers automatically" setting.
// Off means the scheduler announces nothing on its own for that user's nodes;
// the manual POST /api/nodes/{id}/update still works. An error counts as on
// (the default).
type AutoUpdate interface {
	AutoUpdate(ctx context.Context, userID string) (bool, error)
}

// AutoUpdateFunc adapts a function to AutoUpdate.
type AutoUpdateFunc func(ctx context.Context, userID string) (bool, error)

// AutoUpdate implements AutoUpdate.
func (f AutoUpdateFunc) AutoUpdate(ctx context.Context, userID string) (bool, error) {
	return f(ctx, userID)
}

// Config wires a Scheduler.
type Config struct {
	Link  Link
	Store NodeStore
	// Release returns the current release (nil or ErrNoRelease: nothing to roll out).
	Release func() (Release, error)
	// Busy defers updates while a node runs work (nil: never busy). See SetBusy.
	Busy Busy
	// AutoUpdate is the per-user setting (nil: on for everyone). See SetAutoUpdate.
	AutoUpdate AutoUpdate
	// Max and Timeout override MaxConcurrent and DefaultTimeout (tests).
	Max       int
	Timeout   time.Duration
	Recheck   time.Duration
	BusyRetry time.Duration
}

type nodeInfo struct {
	userID string
	linkhub.HelloInfo
}

type job struct {
	userID, nodeID string
	component      string
	version, sha   string
	byPlatform     map[string]string
	manual         bool
	toldBusy       bool // the "waits for the run" line was sent
}

type failKey struct{ nodeID, component, version string }

// Result is the outcome of the last update of one component on a node, as the
// node reported it in its ack.
type Result struct {
	Component  string `json:"component"`
	Version    string `json:"version"` // version that was requested
	OK         bool   `json:"ok"`
	Code       string `json:"code,omitempty"`       // the link's public error code
	RolledBack bool   `json:"rolled_back"`          // the node switched back to Previous
	Running    string `json:"running,omitempty"`    // version active on the node after the attempt
	Restarting bool   `json:"restarting,omitempty"` // link self-update: confirmed by the next hello
	TimedOut   bool   `json:"timed_out,omitempty"`
	Lost       bool   `json:"lost,omitempty"` // the connection ended before an ack
	Message    string `json:"message"`        // the line shown in the panel
	At         int64  `json:"at"`
}

// ackDetail is the extra fields of a link update ack.
type ackDetail struct {
	Code       string `json:"code"`
	RolledBack bool   `json:"rolled_back"`
	Version    string `json:"version"`
	Previous   string `json:"previous"`
	Restarting bool   `json:"restarting"`
}

// Scheduler decides which nodes get an update frame and when: it compares
// reported versions with the manifest, lets at most Max nodes update at once
// (the rest wait in a FIFO queue), holds back nodes that are busy and
// remembers versions a node failed.
type Scheduler struct {
	cfg Config

	mu     sync.Mutex
	busy   Busy
	auto   AutoUpdate
	known  map[string]nodeInfo // last hello of each node
	active map[string]*job     // nodeID -> running update (one slot per node)
	queue  []*job
	failed map[failKey]bool
	// transient counts download_failed nacks per node/component/version: nothing changed on the
	// node, so the job is retried (a hub redeploy makes the proxy answer 503 for a few seconds) up
	// to maxTransientRetries times before the version counts as failed.
	transient map[failKey]int
	results   map[string]map[string]Result // nodeID -> component -> last result

	// Staged rollout (rollout.go); rollout is nil until SetRolloutStore.
	rstore  RolloutStore
	rollout *RolloutState
	rdirty  bool
	nowFn   func() time.Time // tests
	autoOff map[string]bool  // nodes whose owner turned automatic updates off
	host    hostGate         // installer updates (hostgate.go)
}

// New builds a scheduler.
func New(cfg Config) *Scheduler {
	if cfg.Max <= 0 {
		cfg.Max = MaxConcurrent
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Recheck <= 0 {
		cfg.Recheck = DefaultRecheck
	}
	if cfg.BusyRetry <= 0 {
		cfg.BusyRetry = DefaultBusyRetry
	}
	return &Scheduler{
		cfg: cfg, busy: cfg.Busy, auto: cfg.AutoUpdate,
		known: map[string]nodeInfo{}, active: map[string]*job{}, failed: map[failKey]bool{},
		results: map[string]map[string]Result{}, autoOff: map[string]bool{},
	}
}

// SetBusy installs (or with nil removes) the busy hook after construction.
func (s *Scheduler) SetBusy(b Busy) {
	s.mu.Lock()
	s.busy = b
	s.mu.Unlock()
}

// SetAutoUpdate installs (or with nil removes) the per-user setting.
func (s *Scheduler) SetAutoUpdate(a AutoUpdate) {
	s.mu.Lock()
	s.auto = a
	s.mu.Unlock()
}

// Run checks every connected node once at start and then every Recheck, and
// retries busy-deferred updates every BusyRetry, until ctx ends. Hellos are
// handled by Hello, not here.
func (s *Scheduler) Run(ctx context.Context) {
	s.CheckAll()
	t := time.NewTicker(s.cfg.Recheck)
	defer t.Stop()
	b := time.NewTicker(s.cfg.BusyRetry)
	defer b.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.CheckAll()
		case <-b.C:
			s.RolloutTick()
			s.Kick()
		}
	}
}

// Kick starts queued updates whose node has become free (for example when a
// run ended). Safe to call at any time.
func (s *Scheduler) Kick() {
	s.mu.Lock()
	started, waiting := s.pumpLocked()
	s.mu.Unlock()
	s.tellWaiting(waiting)
	s.startAll(started)
}

// Hello records a node's versions, seeds the failure memory from the node's
// stored update_failed, and queues the updates it needs.
func (s *Scheduler) Hello(userID, nodeID string, info linkhub.HelloInfo) {
	if g, ok := s.cfg.Store.(NodeGetter); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		n, err := g.GetNode(ctx, userID, nodeID)
		cancel()
		if err == nil {
			s.SeedFailed(nodeID, n.UpdateFailed)
		}
	}
	s.mu.Lock()
	s.known[nodeID] = nodeInfo{userID: userID, HelloInfo: info}
	s.hostHelloLocked(nodeID)
	s.mu.Unlock()
	s.check(nodeID)
}

// SeedFailed records versions a node reported as failed (hello's
// update_failed: component -> version). They are not announced again until
// the manifest moves on or a manual update is requested.
func (s *Scheduler) SeedFailed(nodeID string, failed map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for comp, ver := range failed {
		if (comp == ComponentAgent || comp == ComponentLink) && ver != "" {
			s.failed[failKey{nodeID, comp, ver}] = true
		}
	}
}

// CheckAll re-evaluates every known node that is still connected.
func (s *Scheduler) CheckAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.known))
	for id := range s.known {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		if !s.cfg.Link.IsOnline(id) {
			s.mu.Lock()
			delete(s.known, id)
			s.mu.Unlock()
			continue
		}
		s.check(id)
	}
}

func (s *Scheduler) release() (Release, bool) {
	if s.cfg.Release == nil {
		return Release{}, false
	}
	r, err := s.cfg.Release()
	if err != nil {
		if !errors.Is(err, ErrNoRelease) {
			log.Printf("updates: release: %v", err)
		}
		return Release{}, false
	}
	return r, true
}

// target is the manifest version and sha256 for a component and node.
func target(r Release, component string, info linkhub.HelloInfo) (job, bool) {
	switch component {
	case ComponentAgent:
		a := r.Manifest.Agent
		if a.Version == "" || a.File == "" || a.SHA256 == "" {
			return job{}, false
		}
		return job{component: component, version: a.Version, sha: a.SHA256}, true
	case ComponentLink:
		l := r.Manifest.Link
		if l.Version == "" {
			return job{}, false
		}
		by := map[string]string{}
		if f := l.LinuxAmd64; f != nil && f.File != "" && f.SHA256 != "" {
			by["linux-amd64"] = f.SHA256
		}
		if f := l.LinuxArm64; f != nil && f.File != "" && f.SHA256 != "" {
			by["linux-arm64"] = f.SHA256
		}
		if len(by) == 0 {
			return job{}, false
		}
		j := job{component: component, version: l.Version, byPlatform: by}
		if info.Arch != "" {
			j.sha = by["linux-"+info.Arch]
			if j.sha == "" {
				return job{}, false // no build for this platform
			}
		}
		return j, true
	}
	return job{}, false
}

func current(info linkhub.HelloInfo, component string) string {
	if component == ComponentLink {
		return info.LinkVersion
	}
	return info.AgentVersion
}

// pruneFailed forgets failures of versions the manifest no longer carries.
// Callers hold s.mu.
func (s *Scheduler) pruneFailed(r Release) {
	for k := range s.failed {
		want := r.Manifest.Agent.Version
		if k.component == ComponentLink {
			want = r.Manifest.Link.Version
		}
		if k.version != want {
			delete(s.failed, k)
		}
	}
}

func (s *Scheduler) autoOn(userID string) bool {
	s.mu.Lock()
	a := s.auto
	s.mu.Unlock()
	if a == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	on, err := a.AutoUpdate(ctx, userID)
	return err != nil || on
}

// check queues the updates a known node needs.
func (s *Scheduler) check(nodeID string) {
	r, ok := s.release()
	want, wantOn := s.hostWant() // hostgate.go: installer the hub serves
	s.mu.Lock()
	if ok {
		s.pruneFailed(r)
	}
	info, known := s.known[nodeID]
	s.mu.Unlock()
	if !ok || !known {
		return
	}
	auto := s.autoOn(info.userID)
	s.mu.Lock()
	s.autoOff[nodeID] = !auto
	opened := s.rolloutStepLocked(r)
	gated := s.rollout != nil && !s.rollout.allows(nodeID) // staged rollout: not this node's turn yet
	if !auto || gated {
		s.dropAutomaticLocked(nodeID)
	}
	for _, comp := range []string{ComponentAgent, ComponentLink} {
		if !auto || gated {
			break
		}
		cur := current(info.HelloInfo, comp)
		if cur == "" {
			continue // the node does not report it (old build): it cannot update that part
		}
		j, ok := target(r, comp, info.HelloInfo)
		if !ok || cur == j.version || s.failed[failKey{nodeID, comp, j.version}] {
			continue
		}
		j.userID, j.nodeID = info.userID, nodeID
		s.enqueueLocked(&j)
	}
	hostHold := s.hostCheckLocked(nodeID, info, want, wantOn, r, true, auto, gated) // hostgate.go
	started, waiting := s.pumpLocked()
	s.mu.Unlock()
	s.persist()
	s.tellWaiting(waiting)
	s.sendHostHold(nodeID, hostHold)
	s.startAll(started)
	if opened {
		s.CheckAll()
	}
}

// dropAutomaticLocked removes queued (not running) automatic jobs of a node.
func (s *Scheduler) dropAutomaticLocked(nodeID string) {
	rest := s.queue[:0:0]
	for _, q := range s.queue {
		if q.nodeID == nodeID && !q.manual {
			continue
		}
		rest = append(rest, q)
	}
	s.queue = rest
}

// enqueueLocked adds j unless the node already runs or waits for that component.
func (s *Scheduler) enqueueLocked(j *job) {
	if a := s.active[j.nodeID]; a != nil && a.component == j.component && a.version == j.version {
		return
	}
	for i, q := range s.queue {
		if q.nodeID == j.nodeID && q.component == j.component {
			j.manual = j.manual || q.manual
			j.toldBusy = q.toldBusy && q.version == j.version
			s.queue[i] = j // newer manifest wins, keeps its place
			return
		}
	}
	s.queue = append(s.queue, j)
}

// pumpLocked moves queued jobs into free slots and returns the ones to start,
// plus the ones that wait for a busy node and have not been announced yet.
// A node that went offline is dropped from the queue (its next hello re-queues).
func (s *Scheduler) pumpLocked() (started, waiting []*job) {
	rest := s.queue[:0:0]
	for _, q := range s.queue {
		if len(s.active) >= s.cfg.Max || s.active[q.nodeID] != nil {
			rest = append(rest, q)
			continue
		}
		if !s.cfg.Link.IsOnline(q.nodeID) {
			continue
		}
		if s.busy != nil && s.busy.Busy(q.nodeID) {
			if !q.toldBusy {
				q.toldBusy = true
				waiting = append(waiting, q)
			}
			rest = append(rest, q)
			continue
		}
		s.active[q.nodeID] = q
		started = append(started, q)
	}
	s.queue = rest
	return started, waiting
}

func (s *Scheduler) tellWaiting(js []*job) {
	for _, j := range js {
		s.cfg.Link.EmitNodeStatus(context.Background(), j.userID, j.nodeID, "",
			"An update of the "+label(j.component)+" to "+j.version+" is ready; it starts when the current run ends")
	}
}

func (s *Scheduler) startAll(js []*job) {
	for _, j := range js {
		s.start(j)
	}
}

// Request starts (or queues) an update for one node regardless of its reported
// version, of earlier failures and of the auto-update setting (the manual POST
// /api/nodes/{id}/update). It still waits while the node is busy. version ""
// or "latest" means the manifest's. queued is true when the update did not
// start yet. Errors: ErrNoRelease, ErrUnknownVersion, linkhub.ErrOffline.
func (s *Scheduler) Request(userID, nodeID, component, version string) (queued bool, err error) {
	if component == "" {
		component = ComponentAgent
	}
	r, ok := s.release()
	if !ok {
		return false, ErrNoRelease
	}
	s.mu.Lock()
	info := s.known[nodeID] // arch may be unknown for a node that has not said hello yet
	j, ok := target(r, component, info.HelloInfo)
	if !ok {
		s.mu.Unlock()
		return false, ErrNoRelease
	}
	if version != "" && version != "latest" && version != j.version {
		s.mu.Unlock()
		return false, ErrUnknownVersion
	}
	if !s.cfg.Link.IsOnline(nodeID) {
		s.mu.Unlock()
		return false, linkhub.ErrOffline
	}
	delete(s.failed, failKey{nodeID, component, j.version})
	j.userID, j.nodeID, j.manual = userID, nodeID, true
	s.enqueueLocked(&j)
	started, waiting := s.pumpLocked()
	for _, q := range s.queue {
		if q == &j {
			queued = true
		}
	}
	s.mu.Unlock()
	s.tellWaiting(waiting)
	s.startAll(started)
	return queued, nil
}

type outcome int

const (
	outcomeOK     outcome = iota
	outcomeFailed         // nack or timeout: remember the version as bad
	outcomeLost           // connection ended (expected for a link restart) or never started
)

func label(component string) string {
	if component == ComponentHost {
		return "server installer"
	}
	if component == ComponentLink {
		return "Synus link"
	}
	return "Synus agent"
}

func (s *Scheduler) start(j *job) {
	if j.component == ComponentHost {
		s.startHost(j) // hostgate.go
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	updating := contracts.NodeStatusUpdating
	_, serr := s.cfg.Store.UpdateNode(ctx, j.userID, j.nodeID, contracts.NodePatch{Status: &updating})
	cancel()
	if serr != nil {
		log.Printf("updates: mark %s updating: %v", j.nodeID, serr)
	}
	data := wire.UpdateData{Component: j.component, Version: j.version, SHA256: j.sha, SHA256ByPlatform: j.byPlatform}
	err := s.cfg.Link.RequestAsync(j.nodeID, wire.FrameUpdate, data, s.cfg.Timeout, func(ack linkhub.Ack, err error) {
		res := Result{Component: j.component, Version: j.version, At: time.Now().Unix()}
		var d ackDetail
		if len(ack.Raw) > 0 {
			_ = json.Unmarshal(ack.Raw, &d)
		}
		res.Code, res.RolledBack, res.Running, res.Restarting = d.Code, d.RolledBack, d.Version, d.Restarting
		o := outcomeFailed
		switch {
		case err == nil && ack.OK:
			res.OK = true
			o = outcomeOK
		case err == nil:
			// nack: the node-supplied text is not forwarded, only its code (a fixed vocabulary).
		case errors.Is(err, linkhub.ErrTimeout):
			res.TimedOut = true
		case errors.Is(err, linkhub.ErrOffline):
			res.Lost = true
			o = outcomeLost
		}
		if !validCode(res.Code) {
			res.Code = ""
		}
		if o == outcomeFailed && err == nil && res.Code == CodeDownloadFailed && s.retryTransient(j) {
			res.Lost, o = true, outcomeLost // retried on the next check; not a failure of this release
		}
		if !VersionPattern.MatchString(res.Running) {
			res.Running = ""
		}
		s.finish(j, o, res)
	})
	if err != nil {
		s.finish(j, outcomeLost, Result{Component: j.component, Version: j.version, Lost: true, At: time.Now().Unix()})
		return
	}
	s.cfg.Link.EmitNodeStatus(context.Background(), j.userID, j.nodeID, "", "Updating the "+label(j.component)+" to "+j.version)
}

// validCode keeps only short machine codes (letters, digits, '_', '-').
func validCode(c string) bool {
	if c == "" || len(c) > 64 {
		return false
	}
	for _, r := range c {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// message is the panel line for a finished update.
func message(r Result, timeout time.Duration) string {
	what := "The update of the " + label(r.Component) + " to " + r.Version
	switch {
	case r.OK && r.Restarting:
		return what + " is installed; the link is restarting to finish it"
	case r.OK:
		return what + " finished"
	case r.Lost:
		return what + " was interrupted because the server disconnected; it is retried when the server is back"
	case r.TimedOut:
		return what + " did not finish within " + timeout.String() + "; it will not be retried automatically"
	case r.Code == CodePreviouslyFailed:
		return what + " was skipped: this version already failed on this server"
	}
	why := ""
	if r.Code != "" {
		why = " (" + r.Code + ")"
	}
	if r.RolledBack {
		back := "the previous version"
		if r.Running != "" {
			back = r.Running
		}
		return what + " failed" + why + " and was rolled back; the server runs " + back
	}
	keeps := "its current version"
	if r.Running != "" {
		keeps = r.Running
	}
	return what + " failed" + why + "; nothing was changed and the server keeps " + keeps
}

// CodeDownloadFailed is the nack code of a node that could not fetch the artifact (nothing changed).
const CodeDownloadFailed = "download_failed"

const maxTransientRetries = 3

// retryTransient reports whether a download_failed nack for j may be retried.
func (s *Scheduler) retryTransient(j *job) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transient == nil {
		s.transient = map[failKey]int{}
	}
	k := failKey{j.nodeID, j.component, j.version}
	s.transient[k]++
	return s.transient[k] <= maxTransientRetries
}

// finish frees the node's slot, records failures and starts the next job.
func (s *Scheduler) finish(j *job, o outcome, res Result) {
	res.Message = message(res, s.cfg.Timeout)
	s.mu.Lock()
	if s.active[j.nodeID] != j {
		s.mu.Unlock()
		return
	}
	delete(s.active, j.nodeID)
	if s.results[j.nodeID] == nil {
		s.results[j.nodeID] = map[string]Result{}
	}
	s.results[j.nodeID][j.component] = res
	var failedMap map[string]string
	if o == outcomeFailed {
		s.failed[failKey{j.nodeID, j.component, j.version}] = true
		failedMap = map[string]string{}
		for k := range s.failed {
			if k.nodeID == j.nodeID {
				failedMap[k.component] = k.version
			}
		}
	}
	started, waiting := s.pumpLocked()
	s.mu.Unlock()

	// Either way the node is serving again (or gone); a hello may follow.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	st := contracts.NodeStatusOnline
	if !s.cfg.Link.IsOnline(j.nodeID) {
		st = contracts.NodeStatusOffline
	}
	p := contracts.NodePatch{Status: &st}
	if failedMap != nil {
		p.UpdateFailed = &failedMap
	}
	_, _ = s.cfg.Store.UpdateNode(ctx, j.userID, j.nodeID, p)
	s.cfg.Link.EmitNodeStatus(ctx, j.userID, j.nodeID, "", res.Message)
	cancel()
	s.tellWaiting(waiting)
	s.startAll(started)
}

// LastResult is the outcome of the last update of component on a node.
func (s *Scheduler) LastResult(nodeID, component string) (Result, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.results[nodeID][component]
	return r, ok
}

// Active and Queued report current load (tests, diagnostics).
func (s *Scheduler) Active() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.active) }

// Queued is the number of updates waiting for a slot or for a busy node.
func (s *Scheduler) Queued() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.queue) }

// UpdatePending reports whether an update is queued or running for the node. The
// mission scheduler uses it to hold the next cycle so the node can go idle and
// update. A failed update leaves the queue and the node is no longer pending.
func (s *Scheduler) UpdatePending(nodeID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[nodeID] != nil {
		return true
	}
	for _, q := range s.queue {
		if q.nodeID == nodeID {
			return true
		}
	}
	return false
}

// NoteUpdateHold tells the node's owner (a node_status log line) that new work
// waits for the update.
func (s *Scheduler) NoteUpdateHold(userID, nodeID string) {
	s.cfg.Link.EmitNodeStatus(context.Background(), userID, nodeID, "",
		"Waiting for the server to finish an update; the next mission cycle starts after it")
}

// Failed reports whether (node, component, version) is remembered as failed.
func (s *Scheduler) Failed(nodeID, component, version string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed[failKey{nodeID, component, version}]
}
