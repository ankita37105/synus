package updates

import (
	"context"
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
	// DefaultTimeout bounds how long a node holds an update slot.
	DefaultTimeout = 20 * time.Minute
	// DefaultRecheck is how often the scheduler re-reads the manifest.
	DefaultRecheck = 10 * time.Minute
)

// Link is the part of the link hub the scheduler needs.
type Link interface {
	IsOnline(nodeID string) bool
	RequestAsync(nodeID, typ string, data any, timeout time.Duration, done func(linkhub.Ack, error)) error
	EmitNodeStatus(ctx context.Context, userID, nodeID, phase, logLine string)
}

// NodeStore is the part of the store the scheduler needs.
type NodeStore interface {
	UpdateNode(ctx context.Context, userID, nodeID string, p contracts.NodePatch) (contracts.Node, error)
}

// Config wires a Scheduler.
type Config struct {
	Link  Link
	Store NodeStore
	// Release returns the current release (nil or ErrNoRelease: nothing to roll out).
	Release func() (Release, error)
	// Max and Timeout override MaxConcurrent and DefaultTimeout (tests).
	Max     int
	Timeout time.Duration
	Recheck time.Duration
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
}

type failKey struct{ nodeID, component, version string }

// Scheduler decides which nodes get an update frame and when: it compares
// reported versions with the manifest, lets at most Max nodes update at once
// (the rest wait in a FIFO queue) and remembers versions a node failed.
type Scheduler struct {
	cfg Config

	mu     sync.Mutex
	known  map[string]nodeInfo // last hello of each node
	active map[string]*job     // nodeID -> running update (one slot per node)
	queue  []*job
	failed map[failKey]bool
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
	return &Scheduler{
		cfg: cfg, known: map[string]nodeInfo{}, active: map[string]*job{}, failed: map[failKey]bool{},
	}
}

// Run checks every connected node once at start and then every Recheck, until
// ctx ends. Hellos are handled by Hello, not here.
func (s *Scheduler) Run(ctx context.Context) {
	s.CheckAll()
	t := time.NewTicker(s.cfg.Recheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.CheckAll()
		}
	}
}

// Hello records a node's versions and queues the updates it needs.
func (s *Scheduler) Hello(userID, nodeID string, info linkhub.HelloInfo) {
	s.mu.Lock()
	s.known[nodeID] = nodeInfo{userID: userID, HelloInfo: info}
	s.mu.Unlock()
	s.check(nodeID)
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

// check queues the updates a known node needs.
func (s *Scheduler) check(nodeID string) {
	r, ok := s.release()
	s.mu.Lock()
	if ok {
		s.pruneFailed(r)
	}
	info, known := s.known[nodeID]
	if !ok || !known {
		s.mu.Unlock()
		return
	}
	for _, comp := range []string{ComponentAgent, ComponentLink} {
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
	started := s.pumpLocked()
	s.mu.Unlock()
	s.startAll(started)
}

// enqueueLocked adds j unless the node already runs or waits for that component.
func (s *Scheduler) enqueueLocked(j *job) {
	if a := s.active[j.nodeID]; a != nil && a.component == j.component && a.version == j.version {
		return
	}
	for i, q := range s.queue {
		if q.nodeID == j.nodeID && q.component == j.component {
			s.queue[i] = j // newer manifest wins, keeps its place
			return
		}
	}
	s.queue = append(s.queue, j)
}

// pumpLocked moves queued jobs into free slots and returns the ones to start.
func (s *Scheduler) pumpLocked() []*job {
	var started []*job
	rest := s.queue[:0:0]
	for _, q := range s.queue {
		if len(s.active) >= s.cfg.Max || s.active[q.nodeID] != nil {
			rest = append(rest, q)
			continue
		}
		s.active[q.nodeID] = q
		started = append(started, q)
	}
	s.queue = rest
	return started
}

func (s *Scheduler) startAll(js []*job) {
	for _, j := range js {
		s.start(j)
	}
}

// Request starts (or queues) an update for one node regardless of its reported
// version and of earlier failures (the manual POST /api/nodes/{id}/update).
// version "" or "latest" means the manifest's. queued is true when no slot was
// free. Errors: ErrNoRelease, ErrUnknownVersion, linkhub.ErrOffline.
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
	j.userID, j.nodeID = userID, nodeID
	s.enqueueLocked(&j)
	started := s.pumpLocked()
	for _, q := range s.queue {
		if q == &j {
			queued = true
		}
	}
	s.mu.Unlock()
	s.startAll(started)
	return queued, nil
}

type outcome int

const (
	outcomeOK     outcome = iota
	outcomeFailed         // nack or timeout: remember the version as bad
	outcomeLost           // connection ended (expected for a link restart) or never started
)

func (s *Scheduler) start(j *job) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	updating := contracts.NodeStatusUpdating
	_, serr := s.cfg.Store.UpdateNode(ctx, j.userID, j.nodeID, contracts.NodePatch{Status: &updating})
	cancel()
	if serr != nil {
		log.Printf("updates: mark %s updating: %v", j.nodeID, serr)
	}
	data := wire.UpdateData{Component: j.component, Version: j.version, SHA256: j.sha, SHA256ByPlatform: j.byPlatform}
	err := s.cfg.Link.RequestAsync(j.nodeID, wire.FrameUpdate, data, s.cfg.Timeout, func(ack linkhub.Ack, err error) {
		switch {
		case err == nil && ack.OK:
			s.finish(j, outcomeOK)
		case err == nil, errors.Is(err, linkhub.ErrTimeout):
			s.finish(j, outcomeFailed) // node-supplied detail is deliberately not forwarded
		case errors.Is(err, linkhub.ErrOffline):
			s.finish(j, outcomeLost)
		default:
			s.finish(j, outcomeFailed)
		}
	})
	if err != nil {
		s.finish(j, outcomeLost)
		return
	}
	s.cfg.Link.EmitNodeStatus(context.Background(), j.userID, j.nodeID, "", "Updating "+j.component+" to "+j.version)
}

// finish frees the node's slot, records failures and starts the next job.
func (s *Scheduler) finish(j *job, o outcome) {
	s.mu.Lock()
	if s.active[j.nodeID] != j {
		s.mu.Unlock()
		return
	}
	delete(s.active, j.nodeID)
	if o == outcomeFailed {
		s.failed[failKey{j.nodeID, j.component, j.version}] = true
	}
	started := s.pumpLocked()
	s.mu.Unlock()

	// Either way the node is serving again (or gone); a hello may follow.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	st := contracts.NodeStatusOnline
	if !s.cfg.Link.IsOnline(j.nodeID) {
		st = contracts.NodeStatusOffline
	}
	_, _ = s.cfg.Store.UpdateNode(ctx, j.userID, j.nodeID, contracts.NodePatch{Status: &st})
	line := "Update of " + j.component + " to " + j.version + " finished"
	switch o {
	case outcomeFailed:
		line = "Update of " + j.component + " failed and was rolled back"
	case outcomeLost:
		line = "Update of " + j.component + " ended (the server disconnected)"
	}
	s.cfg.Link.EmitNodeStatus(ctx, j.userID, j.nodeID, "", line)
	cancel()
	s.startAll(started)
}

// Active and Queued report current load (tests, diagnostics).
func (s *Scheduler) Active() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.active) }

// Queued is the number of updates waiting for a slot.
func (s *Scheduler) Queued() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.queue) }

// Failed reports whether (node, component, version) is remembered as failed.
func (s *Scheduler) Failed(nodeID, component, version string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed[failKey{nodeID, component, version}]
}
