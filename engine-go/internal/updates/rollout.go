package updates

// rollout.go: staged rollout. A new release first goes to a canary set, waits
// until every canary has been healthy on the new version for the soak period,
// then opens for every node. A canary that fails or rolls back pauses the
// release until an admin resumes (retry the canaries) or skips (open it).
// Without a RolloutStore (SetRolloutStore) the gate is off and every node
// updates at once, as before. Updates still never start mid-run (Busy).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Rollout phases of the current release.
const (
	PhaseCanary = "canary" // only the canary set may update
	PhaseOpen   = "open"   // everyone may update
	PhasePaused = "paused" // a canary failed: nobody updates automatically
)

const (
	// DefaultSoakSeconds is how long every canary must stay healthy (15 minutes).
	DefaultSoakSeconds = 15 * 60
	// DefaultCanaryCount is how many healthy servers are picked when the admin chose none.
	DefaultCanaryCount = 1
	maxDone            = 16
	maxCanaryFlags     = 50
)

// ErrNotPaused is returned by ResumeRollout when the release is not paused.
var ErrNotPaused = errors.New("updates: the release is not paused")

// ErrBadRollout is returned for invalid rollout settings or actions.
var ErrBadRollout = errors.New("updates: invalid rollout request")

// RolloutStore persists the rollout state as one JSON document ("" = none yet).
type RolloutStore interface {
	GetUpdateRollout(ctx context.Context) (string, error)
	SaveUpdateRollout(ctx context.Context, state string) error
}

// RolloutState is the persisted rollout state.
type RolloutState struct {
	// Settings (admin Releases page).
	SoakSeconds int      `json:"soak_seconds"`
	CanaryNodes []string `json:"canary_nodes"` // admin-flagged canary servers

	// Progress of the current release.
	ReleaseID    string           `json:"release_id"`
	Phase        string           `json:"phase"`
	Canaries     []string         `json:"canaries"` // the set in use (flagged, or picked)
	Healthy      map[string]int64 `json:"healthy"`  // canary -> unix time it became healthy on the new version
	PausedReason string           `json:"paused_reason,omitempty"`
	PausedAt     int64            `json:"paused_at,omitempty"`
	Done         []string         `json:"done"` // releases that already opened
}

func (st *RolloutState) soak() time.Duration {
	if st.SoakSeconds <= 0 {
		return DefaultSoakSeconds * time.Second
	}
	return time.Duration(st.SoakSeconds) * time.Second
}

// rolloutNode is what the state machine knows about one node.
type rolloutNode struct {
	ID        string
	Online    bool
	AutoOff   bool   // its owner turned automatic updates off
	Agent     string // reported versions ("" = not reported)
	Link      string
	FailedNew bool // the node failed (or rolled back) the new version
}

// rolloutIn is the input of one advance step.
type rolloutIn struct {
	ReleaseID  string
	Pinned     bool // an admin pinned/rolled back to this release: no canary
	AgentVer   string
	LinkVer    string
	Now        int64
	Nodes      []rolloutNode
	CanaryWant int
}

func (n rolloutNode) onNew(in rolloutIn) bool {
	if n.Agent == "" && n.Link == "" {
		return false
	}
	if n.Agent != "" && in.AgentVer != "" && n.Agent != in.AgentVer {
		return false
	}
	if n.Link != "" && in.LinkVer != "" && n.Link != in.LinkVer {
		return false
	}
	return true
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (st *RolloutState) markDone(id string) {
	if contains(st.Done, id) {
		return
	}
	st.Done = append(st.Done, id)
	if len(st.Done) > maxDone {
		st.Done = st.Done[len(st.Done)-maxDone:]
	}
}

// advance moves the state one step. It returns whether the state changed and
// whether the release just opened for everyone.
func (st *RolloutState) advance(in rolloutIn) (changed, opened bool) {
	if in.ReleaseID == "" {
		return false, false
	}
	if st.ReleaseID != in.ReleaseID {
		st.ReleaseID, st.Canaries, st.Healthy = in.ReleaseID, nil, map[string]int64{}
		st.PausedReason, st.PausedAt = "", 0
		if in.Pinned || contains(st.Done, in.ReleaseID) {
			st.Phase = PhaseOpen
			st.markDone(in.ReleaseID)
		} else {
			st.Phase = PhaseCanary
		}
		changed = true
	}
	if st.Phase != PhaseCanary {
		return changed, false
	}
	if st.Healthy == nil {
		st.Healthy = map[string]int64{}
	}
	byID := map[string]rolloutNode{}
	for _, n := range in.Nodes {
		byID[n.ID] = n
	}

	// The canary set: the admin's flagged servers, else the first healthy ones.
	if len(st.CanaryNodes) > 0 {
		if !sameSet(st.Canaries, st.CanaryNodes) {
			st.Canaries = append([]string(nil), st.CanaryNodes...)
			changed = true
		}
	} else {
		keep := []string{}
		for _, id := range st.Canaries {
			n, ok := byID[id]
			if st.Healthy[id] > 0 || (ok && n.Online && !n.AutoOff) {
				keep = append(keep, id)
			}
		}
		want := in.CanaryWant
		if want <= 0 {
			want = DefaultCanaryCount
		}
		if len(keep) < want {
			ids := make([]string, 0, len(byID))
			for id, n := range byID {
				if n.Online && !n.AutoOff && !contains(keep, id) {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			for _, id := range ids {
				if len(keep) >= want {
					break
				}
				keep = append(keep, id)
			}
		}
		if !sameSet(keep, st.Canaries) {
			st.Canaries = keep
			changed = true
		}
	}
	for id := range st.Healthy {
		if !contains(st.Canaries, id) {
			delete(st.Healthy, id)
			changed = true
		}
	}
	if len(st.Canaries) == 0 {
		return changed, false
	}

	// Health of each canary.
	for _, id := range st.Canaries {
		n, ok := byID[id]
		if ok && n.FailedNew {
			st.pause(in.Now, fmt.Sprintf("canary %s failed to update to %s", id, in.AgentVer))
			return true, false
		}
		good := ok && n.Online && n.onNew(in)
		switch {
		case good && st.Healthy[id] == 0:
			st.Healthy[id] = in.Now
			changed = true
		case !good && st.Healthy[id] > 0:
			if ok && n.Online && (n.Agent != "" || n.Link != "") {
				// It was healthy on the new version and now runs another one: rolled back.
				st.pause(in.Now, fmt.Sprintf("canary %s rolled back from %s", id, in.AgentVer))
				return true, false
			}
			delete(st.Healthy, id) // disconnected: the soak starts over
			changed = true
		}
	}
	for _, id := range st.Canaries {
		since := st.Healthy[id]
		if since == 0 || time.Duration(in.Now-since)*time.Second < st.soak() {
			return changed, false
		}
	}
	st.Phase = PhaseOpen
	st.markDone(st.ReleaseID)
	return true, true
}

func (st *RolloutState) pause(now int64, reason string) {
	st.Phase, st.PausedReason, st.PausedAt = PhasePaused, reason, now
}

// allows reports whether node may be updated automatically now.
func (st *RolloutState) allows(nodeID string) bool {
	switch st.Phase {
	case PhaseOpen, "":
		return true
	case PhaseCanary:
		return contains(st.Canaries, nodeID)
	}
	return false
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !contains(b, x) {
			return false
		}
	}
	return true
}

// ---- scheduler integration ----

// RolloutView is the admin-facing snapshot of the rollout.
type RolloutView struct {
	Enabled      bool             `json:"enabled"`
	ReleaseID    string           `json:"release_id"`
	Phase        string           `json:"phase"`
	PausedReason string           `json:"paused_reason,omitempty"`
	PausedAt     int64            `json:"paused_at,omitempty"`
	SoakSeconds  int              `json:"soak_seconds"`
	CanaryNodes  []string         `json:"canary_nodes"`
	Canaries     []string         `json:"canaries"`
	Healthy      map[string]int64 `json:"healthy"`
}

// SetRolloutStore turns the staged rollout on (nil: off) and loads its state.
func (s *Scheduler) SetRolloutStore(rs RolloutStore) {
	st := &RolloutState{}
	if rs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		raw, err := rs.GetUpdateRollout(ctx)
		cancel()
		if err != nil {
			log.Printf("updates: load rollout state: %v", err)
		} else if raw != "" {
			if err := json.Unmarshal([]byte(raw), st); err != nil {
				log.Printf("updates: rollout state unreadable, starting fresh: %v", err)
				st = &RolloutState{}
			}
		}
	}
	s.mu.Lock()
	s.rstore = rs
	s.rollout = nil
	if rs != nil {
		s.rollout = st
	}
	s.mu.Unlock()
}

// persist saves the state when it changed (call without s.mu).
func (s *Scheduler) persist() {
	s.mu.Lock()
	rs, st := s.rstore, s.rollout
	var raw []byte
	if rs != nil && st != nil && s.rdirty {
		raw, _ = json.Marshal(st)
		s.rdirty = false
	}
	s.mu.Unlock()
	if raw == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rs.SaveUpdateRollout(ctx, string(raw)); err != nil {
		log.Printf("updates: save rollout state: %v", err)
		s.mu.Lock()
		s.rdirty = true
		s.mu.Unlock()
	}
}

// rolloutInLocked builds the state machine input. Callers hold s.mu.
func (s *Scheduler) rolloutInLocked(r Release) rolloutIn {
	in := rolloutIn{
		ReleaseID: ReleaseID(r.Manifest), Pinned: r.Pinned, Now: s.clock().Unix(),
		AgentVer: r.Manifest.Agent.Version, LinkVer: r.Manifest.Link.Version,
		CanaryWant: DefaultCanaryCount,
	}
	ids := map[string]bool{}
	for id := range s.known {
		ids[id] = true
	}
	if s.rollout != nil {
		for _, id := range s.rollout.CanaryNodes {
			ids[id] = true
		}
	}
	for id := range ids {
		n := rolloutNode{ID: id, AutoOff: s.autoOff[id]}
		if info, ok := s.known[id]; ok {
			n.Online = s.cfg.Link.IsOnline(id)
			n.Agent, n.Link = info.AgentVersion, info.LinkVersion
		}
		if (in.AgentVer != "" && s.nodeFailedLocked(id, ComponentAgent, in.AgentVer)) ||
			(in.LinkVer != "" && s.nodeFailedLocked(id, ComponentLink, in.LinkVer)) {
			n.FailedNew = true
		}
		in.Nodes = append(in.Nodes, n)
	}
	return in
}

func (s *Scheduler) clock() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *Scheduler) nodeFailedLocked(id, comp, ver string) bool {
	if s.failed[failKey{id, comp, ver}] {
		return true
	}
	res, ok := s.results[id][comp]
	return ok && res.Version == ver && !res.OK && !res.Lost
}

// rolloutStepLocked advances the state and reports whether the release
// just opened. Callers hold s.mu and call persist/CheckAll afterwards.
func (s *Scheduler) rolloutStepLocked(r Release) (opened bool) {
	if s.rollout == nil {
		return false
	}
	changed, opened := s.rollout.advance(s.rolloutInLocked(r))
	if changed {
		s.rdirty = true
	}
	return opened
}

// RolloutTick advances the rollout from the clock (soak elapsed) and starts
// the updates of everyone when the release opens. Run calls it every BusyRetry.
func (s *Scheduler) RolloutTick() {
	r, ok := s.release()
	if !ok {
		return
	}
	s.mu.Lock()
	opened := s.rolloutStepLocked(r)
	s.mu.Unlock()
	s.persist()
	if opened {
		s.CheckAll()
	}
}

// Rollout returns the current rollout state.
func (s *Scheduler) Rollout() RolloutView {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rollout == nil {
		return RolloutView{Phase: PhaseOpen, SoakSeconds: DefaultSoakSeconds, CanaryNodes: []string{}, Canaries: []string{}, Healthy: map[string]int64{}}
	}
	st := s.rollout
	v := RolloutView{
		Enabled: true, ReleaseID: st.ReleaseID, Phase: st.Phase, PausedReason: st.PausedReason, PausedAt: st.PausedAt,
		SoakSeconds: int(st.soak() / time.Second), CanaryNodes: append([]string{}, st.CanaryNodes...),
		Canaries: append([]string{}, st.Canaries...), Healthy: map[string]int64{},
	}
	for k, t := range st.Healthy {
		v.Healthy[k] = t
	}
	if v.Phase == "" {
		v.Phase = PhaseOpen
	}
	return v
}

// ConfigureRollout sets the soak time and the admin-flagged canary servers.
// soakSeconds <= 0 keeps the current value.
func (s *Scheduler) ConfigureRollout(soakSeconds int, canaryNodes []string) error {
	if soakSeconds > 7*24*3600 || len(canaryNodes) > maxCanaryFlags {
		return ErrBadRollout
	}
	seen := map[string]bool{}
	clean := []string{}
	for _, id := range canaryNodes {
		if id == "" || len(id) > 128 || seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, id)
	}
	s.mu.Lock()
	if s.rollout == nil {
		s.mu.Unlock()
		return ErrBadRollout
	}
	if soakSeconds > 0 {
		s.rollout.SoakSeconds = soakSeconds
	}
	s.rollout.CanaryNodes = clean
	s.rdirty = true
	s.mu.Unlock()
	s.RolloutTick()
	s.persist()
	s.CheckAll()
	return nil
}

// ResumeRollout retries a paused release: the failure marks of the canaries
// are cleared and the canary phase starts over.
func (s *Scheduler) ResumeRollout() error {
	s.mu.Lock()
	st := s.rollout
	if st == nil || st.Phase != PhasePaused {
		s.mu.Unlock()
		return ErrNotPaused
	}
	for k := range s.failed {
		if contains(st.Canaries, k.nodeID) {
			delete(s.failed, k)
		}
	}
	type owner struct{ user, node string }
	var clear []owner
	for _, id := range st.Canaries {
		delete(s.results, id)
		if info, ok := s.known[id]; ok {
			clear = append(clear, owner{info.userID, id})
		}
	}
	st.Phase, st.PausedReason, st.PausedAt = PhaseCanary, "", 0
	st.Healthy = map[string]int64{}
	if len(st.CanaryNodes) == 0 {
		st.Canaries = nil // pick again
	}
	s.rdirty = true
	s.mu.Unlock()
	// The node row remembers the failed version across hellos: forget it too.
	for _, o := range clear {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		empty := map[string]string{}
		_, _ = s.cfg.Store.UpdateNode(ctx, o.user, o.node, contracts.NodePatch{UpdateFailed: &empty})
		cancel()
	}
	s.persist()
	s.CheckAll()
	return nil
}

// SkipRollout opens the current release for everyone now (canary phase or paused).
func (s *Scheduler) SkipRollout() error {
	s.mu.Lock()
	st := s.rollout
	if st == nil || st.Phase == PhaseOpen || st.Phase == "" {
		s.mu.Unlock()
		return ErrBadRollout
	}
	st.Phase, st.PausedReason, st.PausedAt = PhaseOpen, "", 0
	st.markDone(st.ReleaseID)
	s.rdirty = true
	s.mu.Unlock()
	s.persist()
	s.CheckAll()
	return nil
}
