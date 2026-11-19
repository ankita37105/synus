package updates

// hostgate.go: installer (install.sh) self-updates go through the same gate as
// agent and link updates. A link that announces CapHostUpdateGate reports the
// installer it runs in hello.host_sha and never re-runs install.sh on its own
// once the hub sent a host_update frame on the connection:
//
//	{"allowed":false,"reason":"..."}  once per hello: the hub decides (hold)
//	{"allowed":true,"sha256":"<hex>"} the node got an update slot: run exactly
//	                                   this script, ack when it finished
//
// The decision uses the staged rollout (RolloutState.allows), an admin pin
// (no installer updates while an older release is pinned: install.sh would
// pull the latest bundle), the owner's auto_update_servers setting, the
// node's busy state and the scheduler's MaxConcurrent slots (a host job holds
// the node's one slot like an agent or link update). Links without the cap
// and hubs without SetHostScript keep the old behavior (the link decides).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Host update frame, capability, component and ack codes (mirror link/internal/link/hostupdate.go).
const (
	ComponentHost     = "host"
	FrameHostUpdate   = "host_update"
	CapHostUpdateGate = "host_update_gate"

	CodeHostMismatch  = "host_update_mismatch"
	CodeHostRefused   = "host_update_refused"
	CodeHostFailed    = "host_update_failed"
	CodeHostBackoff   = "host_update_backoff"
	CodeHostPending   = "host_update_pending"
	CodeHostCheck     = "host_update_check"
	CodeHostNoInstall = "host_update_unavailable"
)

// Hold reasons sent in host_update {"allowed":false}.
const (
	HostHoldNoInstaller = "no_installer"
	HostHoldNoBaseline  = "no_baseline"
	HostHoldUpToDate    = "up_to_date"
	HostHoldAutoOff     = "auto_update_off"
	HostHoldPinned      = "pinned"
	HostHoldRollout     = "rollout"
	HostHoldFailed      = "failed_before"
	HostHoldRetryLater  = "retry_later"
	HostHoldQueued      = "queued" // allowed, waiting for a free slot (the grant follows)
	HostHoldCanary      = "canary" // a new installer runs on one server first
	HostHoldHalted      = "halted" // the installer failed on other servers: stopped fleet-wide
)

const (
	// HostTimeout bounds one granted installer update (the link waits up to 55 minutes).
	HostTimeout = 60 * time.Minute
	// hostWantTTL is how long the served installer's sha256 is cached.
	hostWantTTL = time.Minute
	// hostRetryAfter / hostBackoffRetry space out grants the node could not start.
	hostRetryAfter   = 10 * time.Minute
	hostBackoffRetry = time.Hour
	hostHoldTimeout  = 30 * time.Second
)

var shaPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// HostUpdateData is the host_update frame (hub -> node).
type HostUpdateData struct {
	Allowed bool   `json:"allowed"`
	SHA256  string `json:"sha256,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// hostGate is the scheduler's installer-update state. script is guarded by
// cmu (with the cache); the maps by Scheduler.mu.
type hostGate struct {
	cmu    sync.Mutex
	script func() ([]byte, error)
	want   string
	wantAt time.Time

	told    map[string]bool      // a hold was sent since the node's last hello
	failed  map[string]string    // nodeID -> installer sha that failed (not retried until it changes)
	retryAt map[string]time.Time // nodeID -> no new grant before

	// Fleet-wide installer canary. An install.sh-only change keeps the release id
	// (ReleaseID is agent+link versions), so the staged rollout is already open
	// for it: without this, a broken installer would be granted to the whole
	// fleet, MaxConcurrent at a time. A new installer sha goes to one server at a
	// time (a flagged canary first) until one confirmed it, and stops once too
	// many servers failed it.
	granted map[string]string        // nodeID -> last installer sha granted to it
	lost    map[string]hostLost      // nodeID -> grant whose ack was lost (installer restarted the link)
	fleet   map[string]*hostFleetSHA // installer sha -> outcomes
}

type hostLost struct {
	sha string
	at  time.Time
}

type hostFleetSHA struct{ ok, bad map[string]bool }

// hostFleetLocked is the outcome record of sha (created on demand).
func (g *hostGate) hostFleetLocked(sha string) *hostFleetSHA {
	if g.fleet == nil {
		g.fleet = map[string]*hostFleetSHA{}
	}
	f := g.fleet[sha]
	if f == nil {
		f = &hostFleetSHA{ok: map[string]bool{}, bad: map[string]bool{}}
		g.fleet[sha] = f
	}
	return f
}

// halted: the installer failed on too many servers (any failure before the
// first success; afterwards more than one in ten). Only a new installer resumes.
func (f *hostFleetSHA) halted() bool { return len(f.bad) > 0 && len(f.bad) >= 1+len(f.ok)/10 }

// hostCanaryHoldLocked is why nodeID must wait while want has not succeeded on
// any server yet ("" = it may take the one canary slot).
func (s *Scheduler) hostCanaryHoldLocked(nodeID, want string) string {
	g := &s.host
	f := g.hostFleetLocked(want)
	if f.halted() {
		return HostHoldHalted
	}
	if len(f.ok) > 0 {
		return ""
	}
	if a := s.active[nodeID]; a != nil && a.component == ComponentHost && a.sha == want {
		return ""
	}
	for id, a := range s.active {
		if id != nodeID && a.component == ComponentHost && a.sha == want {
			return HostHoldCanary
		}
	}
	for _, q := range s.queue {
		if q.nodeID != nodeID && q.component == ComponentHost && q.sha == want {
			return HostHoldCanary
		}
	}
	now := s.clock()
	for id, l := range g.lost {
		if id != nodeID && l.sha == want && now.Sub(l.at) < HostTimeout {
			return HostHoldCanary // its result is confirmed by its next hello
		}
	}
	// A flagged (or picked) canary of the staged rollout goes first when one can take it.
	if s.rollout != nil {
		var cands []string
		for _, id := range append(append([]string(nil), s.rollout.CanaryNodes...), s.rollout.Canaries...) {
			if info, ok := s.known[id]; ok && wire.HasCap(info.Caps, CapHostUpdateGate) &&
				info.HostSHA != want && g.failed[id] != want && s.cfg.Link.IsOnline(id) {
				cands = append(cands, id)
			}
		}
		if len(cands) > 0 && !contains(cands, nodeID) {
			return HostHoldCanary
		}
	}
	return ""
}

// SetHostScript turns the installer gate on: script returns exactly the bytes
// GET /install.sh serves (nil: off, links decide on their own as before).
func (s *Scheduler) SetHostScript(script func() ([]byte, error)) {
	s.host.cmu.Lock()
	s.host.script, s.host.want, s.host.wantAt = script, "", time.Time{}
	s.host.cmu.Unlock()
}

// hostWant is the sha256 of the installer the hub serves ("" = gate off or no
// installer). Call without s.mu.
func (s *Scheduler) hostWant() (want string, on bool) {
	g := &s.host
	g.cmu.Lock()
	defer g.cmu.Unlock()
	if g.script == nil {
		return "", false
	}
	if !g.wantAt.IsZero() && time.Since(g.wantAt) < hostWantTTL {
		return g.want, true
	}
	b, err := g.script()
	g.want, g.wantAt = "", time.Now()
	if err == nil && len(b) > 0 {
		sum := sha256.Sum256(b)
		g.want = hex.EncodeToString(sum[:])
	}
	return g.want, true
}

// hostHelloLocked forgets that a hold was sent (a new connection starts ungated).
func (s *Scheduler) hostHelloLocked(nodeID string) {
	delete(s.host.told, nodeID)
}

// hostReasonLocked is why the node may not update its installer now ("" = it may).
func (s *Scheduler) hostReasonLocked(nodeID string, info nodeInfo, want string, r Release, haveRel, auto, gated bool) string {
	g := &s.host
	switch {
	case want == "":
		return HostHoldNoInstaller
	case !shaPattern.MatchString(info.HostSHA):
		return HostHoldNoBaseline // the link records its baseline on its own
	case info.HostSHA == want:
		return HostHoldUpToDate
	case !auto:
		return HostHoldAutoOff
	case haveRel && r.Pinned:
		return HostHoldPinned
	case gated:
		return HostHoldRollout
	case g.failed[nodeID] == want:
		return HostHoldFailed
	case s.clock().Before(g.retryAt[nodeID]):
		return HostHoldRetryLater
	}
	return s.hostCanaryHoldLocked(nodeID, want)
}

// hostCheckLocked queues the node's installer update when allowed and returns
// the hold frame to send (nil: none). Callers hold s.mu and send it with
// sendHostHold after unlocking.
func (s *Scheduler) hostCheckLocked(nodeID string, info nodeInfo, want string, on bool, r Release, haveRel, auto, gated bool) *HostUpdateData {
	if !on || !wire.HasCap(info.Caps, CapHostUpdateGate) {
		return nil
	}
	g := &s.host
	if g.failed == nil {
		g.told, g.failed, g.retryAt = map[string]bool{}, map[string]string{}, map[string]time.Time{}
	}
	if f, ok := g.failed[nodeID]; ok && f != want {
		delete(g.failed, nodeID) // a newer installer is tried again
	}
	for sha := range g.fleet {
		if sha != want {
			delete(g.fleet, sha) // outcomes of installers the hub no longer serves
		}
	}
	if want != "" && info.HostSHA == want && g.granted[nodeID] == want {
		// It reports the installer it was granted: confirmed (also after a lost ack).
		g.hostFleetLocked(want).ok[nodeID] = true
		delete(g.lost, nodeID)
	}
	reason := s.hostReasonLocked(nodeID, info, want, r, haveRel, auto, gated)
	if reason == "" {
		s.enqueueLocked(&job{userID: info.userID, nodeID: nodeID, component: ComponentHost, version: short(want), sha: want})
		reason = HostHoldQueued
	} else {
		s.dropHostLocked(nodeID)
	}
	if g.told[nodeID] {
		return nil
	}
	g.told[nodeID] = true
	return &HostUpdateData{Allowed: false, Reason: reason}
}

// dropHostLocked removes a queued (not running) installer job of the node.
func (s *Scheduler) dropHostLocked(nodeID string) {
	rest := s.queue[:0:0]
	for _, q := range s.queue {
		if q.nodeID == nodeID && q.component == ComponentHost && !q.manual {
			continue
		}
		rest = append(rest, q)
	}
	s.queue = rest
}

// sendHostHold tells the node that the hub gates its installer updates.
func (s *Scheduler) sendHostHold(nodeID string, d *HostUpdateData) {
	if d == nil {
		return
	}
	if err := s.cfg.Link.RequestAsync(nodeID, FrameHostUpdate, *d, hostHoldTimeout, func(linkhub.Ack, error) {}); err != nil {
		s.mu.Lock()
		delete(s.host.told, nodeID) // try again on the next check
		s.mu.Unlock()
	}
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// startHost grants the node's slot to an installer update.
func (s *Scheduler) startHost(j *job) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	updating := contracts.NodeStatusUpdating
	_, serr := s.cfg.Store.UpdateNode(ctx, j.userID, j.nodeID, contracts.NodePatch{Status: &updating})
	cancel()
	if serr != nil {
		log.Printf("updates: mark %s updating: %v", j.nodeID, serr)
	}
	s.mu.Lock()
	if s.host.granted == nil {
		s.host.granted = map[string]string{}
	}
	s.host.granted[j.nodeID] = j.sha
	s.mu.Unlock()
	data := HostUpdateData{Allowed: true, SHA256: j.sha}
	err := s.cfg.Link.RequestAsync(j.nodeID, FrameHostUpdate, data, HostTimeout, func(ack linkhub.Ack, err error) {
		s.finishHost(j, ack, err)
	})
	if err != nil {
		s.finishHost(j, linkhub.Ack{}, err)
		return
	}
	s.cfg.Link.EmitNodeStatus(context.Background(), j.userID, j.nodeID, "", "Updating the server installer ("+j.version+")")
}

type hostAck struct {
	Code   string `json:"code"`
	SHA256 string `json:"sha256"`
}

// hostOutcome maps a host_update ack to the result and what to remember.
func hostOutcome(j *job, ack linkhub.Ack, err error) (res Result, failed bool, retry time.Duration) {
	res = Result{Component: ComponentHost, Version: j.version, At: time.Now().Unix()}
	var d hostAck
	if len(ack.Raw) > 0 {
		_ = json.Unmarshal(ack.Raw, &d)
	}
	if validCode(d.Code) {
		res.Code = d.Code
	}
	if shaPattern.MatchString(d.SHA256) {
		res.Running = short(d.SHA256)
	}
	switch {
	case err == nil && ack.OK:
		res.OK = true
	case err == nil:
		switch res.Code {
		case CodeHostRefused, CodeHostFailed:
			failed = true
		case CodeHostBackoff:
			retry = hostBackoffRetry
		default: // busy, mismatch (hub mid-redeploy), pending, check, unavailable: try again later
			retry = hostRetryAfter
		}
	case errors.Is(err, linkhub.ErrTimeout):
		res.TimedOut, failed = true, true
	default: // offline: expected when the installer restarts the link; the next hello tells
		res.Lost = true
	}
	res.Message = hostMessage(res, retry > 0)
	return res, failed, retry
}

func hostMessage(r Result, retry bool) string {
	what := "The server installer update (" + r.Version + ")"
	switch {
	case r.OK:
		return what + " finished"
	case r.Lost:
		return what + " restarted the Synus link; the result is confirmed when the server reconnects"
	case r.TimedOut:
		return what + " did not finish within " + HostTimeout.String() + "; it will not be retried automatically"
	case r.Code == CodeHostRefused:
		return what + " was skipped: automatic updates are turned off on this server"
	case retry:
		return "" // not started (busy, backoff, mid-redeploy): retried quietly
	}
	return what + " failed; the server keeps its current installer"
}

// finishHost frees the node's slot and starts the next job.
func (s *Scheduler) finishHost(j *job, ack linkhub.Ack, err error) {
	res, failed, retry := hostOutcome(j, ack, err)
	s.mu.Lock()
	if s.active[j.nodeID] != j {
		s.mu.Unlock()
		return
	}
	delete(s.active, j.nodeID)
	if s.results[j.nodeID] == nil {
		s.results[j.nodeID] = map[string]Result{}
	}
	s.results[j.nodeID][ComponentHost] = res
	g := &s.host
	if g.failed == nil {
		g.told, g.failed, g.retryAt = map[string]bool{}, map[string]string{}, map[string]time.Time{}
	}
	if g.lost == nil {
		g.lost = map[string]hostLost{}
	}
	if res.Code == CodeHostBackoff && g.lost[j.nodeID].sha == j.sha {
		// The earlier grant of this installer lost its ack (the link restarted) and the
		// link now backs off: that run failed.
		failed, retry = true, 0
		res.Message = hostMessage(Result{Component: res.Component, Version: res.Version, Code: CodeHostFailed}, false)
	}
	switch {
	case res.OK && (res.Running == "" || res.Running == short(j.sha)):
		g.hostFleetLocked(j.sha).ok[j.nodeID] = true
		delete(g.lost, j.nodeID)
	case failed:
		g.hostFleetLocked(j.sha).bad[j.nodeID] = true
		delete(g.lost, j.nodeID)
	case res.Lost:
		g.lost[j.nodeID] = hostLost{sha: j.sha, at: s.clock()}
	}
	if failed {
		g.failed[j.nodeID] = j.sha
	}
	if retry > 0 {
		g.retryAt[j.nodeID] = s.clock().Add(retry)
	}
	if res.OK {
		// The node now runs j.sha (or reported it is current): the stale hello value must
		// not queue the same update again before the next hello.
		if info, ok := s.known[j.nodeID]; ok {
			info.HostSHA = j.sha
			if res.Running != "" && res.Running != short(j.sha) {
				info.HostSHA = "" // it runs something else: wait for its next hello
			}
			s.known[j.nodeID] = info
		}
	}
	started, waiting := s.pumpLocked()
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	st := contracts.NodeStatusOnline
	if !s.cfg.Link.IsOnline(j.nodeID) {
		st = contracts.NodeStatusOffline
	}
	_, _ = s.cfg.Store.UpdateNode(ctx, j.userID, j.nodeID, contracts.NodePatch{Status: &st})
	if res.Message != "" {
		s.cfg.Link.EmitNodeStatus(ctx, j.userID, j.nodeID, "", res.Message)
	} else {
		s.cfg.Link.EmitNodeStatus(ctx, j.userID, j.nodeID, "", "")
	}
	cancel()
	s.tellWaiting(waiting)
	s.startAll(started)
}
