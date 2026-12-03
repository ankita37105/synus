package updates

// rollout.go: staged rollout. A new release first goes to a canary set and
// waits until every canary has been healthy on the new version for the soak
// period. It then opens in percent waves (default 10%, 50%, 100% of the
// servers); each wave soaks too. A canary that fails or rolls back pauses the
// release; in a wave, failures, rollbacks and node-reported errors are counted
// and the release pauses once they pass the error threshold. A paused release
// waits until an admin resumes (retry) or skips (open it for everyone).
//
// The canary set is the admin's flagged servers. Without flagged servers the
// release waits at the canary stage for the admin (no customer server is
// picked at random) unless the admin explicitly allowed auto-pick.
//
// Without a RolloutStore (SetRolloutStore) the gate is off and every node
// updates at once, as before. Updates still never start mid-run (Busy).
//
// The persisted JSON only gained optional fields: a state written by an older
// hub loads (no waves -> default waves, no threshold -> default), and an older
// hub reading a newer state ignores the unknown fields.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Rollout phases of the current release.
const (
	PhaseCanary = "canary" // only the canary set may update
	PhaseWave   = "wave"   // the canaries plus the servers of the current wave may update
	PhaseOpen   = "open"   // everyone may update
	PhasePaused = "paused" // a canary failed or a wave passed the error threshold: nobody updates automatically
)

const (
	// DefaultSoakSeconds is how long every canary, and then every wave, must stay healthy (60 minutes).
	DefaultSoakSeconds = 60 * 60
	// DefaultCanaryCount is how many healthy servers are picked when auto-pick is allowed and the admin chose none.
	DefaultCanaryCount = 1
	// DefaultErrorThreshold: a wave pauses once more than this share of its servers failed (0-1 = ratio, >= 1 = count).
	DefaultErrorThreshold = 0.1
	// NodeErrorLimit is how many node-reported errors during a soak make that node count as failing.
	NodeErrorLimit = 3
	maxDone        = 16
	maxCanaryFlags = 50
	maxWaves       = 10
	maxWaveNodes   = 20000
)

// DefaultWaves are the percent waves after the canary stage.
var DefaultWaves = []int{10, 50, 100}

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
	SoakSeconds    int      `json:"soak_seconds"`
	CanaryNodes    []string `json:"canary_nodes"`               // admin-flagged canary servers
	AutoPickCanary bool     `json:"auto_pick_canary,omitempty"` // no flagged canary: the hub may pick one
	Waves          []int    `json:"waves,omitempty"`            // percent waves after the canary (nil = DefaultWaves)
	ErrorThreshold float64  `json:"error_threshold,omitempty"`  // 0 = DefaultErrorThreshold

	// Progress of the current release.
	ReleaseID    string           `json:"release_id"`
	Phase        string           `json:"phase"`
	Canaries     []string         `json:"canaries"` // the set in use (flagged, or picked)
	Healthy      map[string]int64 `json:"healthy"`  // canary -> unix time it became healthy on the new version
	PausedReason string           `json:"paused_reason,omitempty"`
	PausedAt     int64            `json:"paused_at,omitempty"`
	PausedPhase  string           `json:"paused_phase,omitempty"` // phase the release paused in (canary or wave)
	Done         []string         `json:"done"`                   // releases that already opened

	Wave         int              `json:"wave_index,omitempty"`     // current wave (index into waves)
	WaveStarted  int64            `json:"wave_started,omitempty"`   // unix time the current wave began
	WaveFirstNew int64            `json:"wave_first_new,omitempty"` // first time a server of the current wave ran the new version
	WaveNodes    []string         `json:"wave_nodes,omitempty"`     // servers allowed so far by the waves
	Updated      map[string]int64 `json:"updated,omitempty"`        // server -> first seen on the new version (rollback detection)
	NodeErrors   map[string]int   `json:"node_errors,omitempty"`    // server -> errors it reported on the new version
	FailedNodes  []string         `json:"failed_nodes,omitempty"`   // servers counted as failing this release
}

func (st *RolloutState) soak() time.Duration {
	if st.SoakSeconds <= 0 {
		return DefaultSoakSeconds * time.Second
	}
	return time.Duration(st.SoakSeconds) * time.Second
}

// waves returns the normalized waves: ascending, 1..100, ending at 100.
func (st *RolloutState) waves() []int {
	w := normWaves(st.Waves)
	if w == nil {
		return append([]int(nil), DefaultWaves...)
	}
	return w
}

// normWaves cleans a wave list; nil when empty.
func normWaves(in []int) []int {
	if len(in) == 0 {
		return nil
	}
	out := []int{}
	for _, p := range in {
		if p < 1 {
			continue
		}
		if p > 100 {
			p = 100
		}
		if len(out) == 0 || p > out[len(out)-1] {
			out = append(out, p)
		}
	}
	if len(out) == 0 || out[len(out)-1] != 100 {
		out = append(out, 100)
	}
	return out
}

func (st *RolloutState) threshold() float64 {
	if st.ErrorThreshold <= 0 {
		return DefaultErrorThreshold
	}
	return st.ErrorThreshold
}

// allowedFailures is how many failing servers a wave of size n tolerates.
func allowedFailures(t float64, n int) int {
	if t >= 1 {
		return int(t)
	}
	return int(math.Floor(t * float64(n)))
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

// rolledBack: the node ran the new version earlier and now reports another one.
func (st *RolloutState) rolledBack(n rolloutNode, in rolloutIn) bool {
	return st.Updated[n.ID] > 0 && n.Online && (n.Agent != "" || n.Link != "") && !n.onNew(in)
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

func (st *RolloutState) resetProgress() {
	st.Canaries, st.Healthy = nil, map[string]int64{}
	st.PausedReason, st.PausedAt, st.PausedPhase = "", 0, ""
	st.Wave, st.WaveStarted, st.WaveFirstNew, st.WaveNodes = 0, 0, 0, nil
	st.Updated, st.NodeErrors, st.FailedNodes = nil, nil, nil
}

// advance moves the state one step. It returns whether the state changed and
// whether more servers may update now (a wave began or the release opened).
func (st *RolloutState) advance(in rolloutIn) (changed, opened bool) {
	if in.ReleaseID == "" {
		return false, false
	}
	if st.ReleaseID != in.ReleaseID {
		st.ReleaseID = in.ReleaseID
		st.resetProgress()
		if in.Pinned || contains(st.Done, in.ReleaseID) {
			st.Phase = PhaseOpen
			st.markDone(in.ReleaseID)
		} else {
			st.Phase = PhaseCanary
		}
		changed = true
	}
	if st.Healthy == nil {
		st.Healthy = map[string]int64{}
	}
	if st.Phase != PhaseCanary && st.Phase != PhaseWave {
		return changed, false
	}
	byID := map[string]rolloutNode{}
	for _, n := range in.Nodes {
		byID[n.ID] = n
	}
	if st.noteNew(in) {
		changed = true
	}
	if st.Phase == PhaseWave {
		c, o := st.advanceWave(in, byID)
		return changed || c, o
	}

	// The canary set: the admin's flagged servers; else, only when the admin
	// allowed it, the first healthy ones; else nobody (wait for the admin).
	switch {
	case len(st.CanaryNodes) > 0:
		if !sameSet(st.Canaries, st.CanaryNodes) {
			st.Canaries = append([]string(nil), st.CanaryNodes...)
			changed = true
		}
	case st.AutoPickCanary:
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
	default:
		if len(st.Canaries) > 0 {
			st.Canaries = nil // waiting for the admin to flag a canary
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
			st.addFailed(id)
			st.pause(in.Now, fmt.Sprintf("canary %s failed to update to %s", id, newLabel(in)))
			return true, false
		}
		if ok && st.NodeErrors[id] >= NodeErrorLimit {
			st.addFailed(id)
			st.pause(in.Now, fmt.Sprintf("canary %s reported %d errors on %s", id, st.NodeErrors[id], newLabel(in)))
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
				st.addFailed(id)
				st.pause(in.Now, fmt.Sprintf("canary %s rolled back from %s", id, newLabel(in)))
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
	st.startWave(0, in, byID)
	return true, true
}

func newLabel(in rolloutIn) string {
	if in.AgentVer != "" {
		return in.AgentVer
	}
	return in.LinkVer
}

// noteNew records the first time each allowed server ran the new version.
func (st *RolloutState) noteNew(in rolloutIn) bool {
	changed := false
	for _, n := range in.Nodes {
		if st.Updated[n.ID] > 0 || !n.Online || !n.onNew(in) || !st.allows(n.ID) {
			continue
		}
		if st.Updated == nil {
			st.Updated = map[string]int64{}
		}
		if len(st.Updated) >= maxWaveNodes {
			break
		}
		st.Updated[n.ID] = in.Now
		if st.Phase == PhaseWave && st.WaveFirstNew == 0 && contains(st.WaveNodes, n.ID) && !contains(st.Canaries, n.ID) {
			st.WaveFirstNew = in.Now
		}
		changed = true
	}
	return changed
}

func (st *RolloutState) addFailed(id string) bool {
	if contains(st.FailedNodes, id) {
		return false
	}
	st.FailedNodes = append(st.FailedNodes, id)
	sort.Strings(st.FailedNodes)
	return true
}

// rank orders servers for the waves: stable per release, different between releases.
func rank(release, id string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(release))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(id))
	return h.Sum64()
}

// startWave enters wave i (or opens the release after the last wave). Waves that
// add no server are passed through without a soak.
func (st *RolloutState) startWave(i int, in rolloutIn, byID map[string]rolloutNode) {
	waves := st.waves()
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool {
		ra, rb := rank(st.ReleaseID, ids[a]), rank(st.ReleaseID, ids[b])
		if ra != rb {
			return ra < rb
		}
		return ids[a] < ids[b]
	})
	for ; i < len(waves); i++ {
		if waves[i] >= 100 {
			break
		}
		before := len(st.WaveNodes)
		size := int(math.Ceil(float64(len(ids)) * float64(waves[i]) / 100))
		allowed := 0
		for _, id := range ids {
			if st.allows(id) {
				allowed++
			}
		}
		for _, id := range ids {
			if allowed >= size || len(st.WaveNodes) >= maxWaveNodes {
				break
			}
			if contains(st.Canaries, id) || contains(st.WaveNodes, id) {
				continue
			}
			st.WaveNodes = append(st.WaveNodes, id)
			allowed++
		}
		if len(st.WaveNodes) > before {
			st.Phase, st.Wave = PhaseWave, i
			st.WaveStarted, st.WaveFirstNew = in.Now, 0
			st.NodeErrors = nil // the soak of the new wave starts clean
			return
		}
	}
	st.Phase, st.Wave = PhaseOpen, len(waves)-1
	st.markDone(st.ReleaseID)
}

// advanceWave checks the health of the servers allowed so far and moves to the
// next wave once the soak passed.
func (st *RolloutState) advanceWave(in rolloutIn, byID map[string]rolloutNode) (changed, opened bool) {
	size := 0
	for _, id := range st.Canaries {
		if _, ok := byID[id]; ok {
			size++
		}
	}
	for _, id := range st.WaveNodes {
		if _, ok := byID[id]; ok && !contains(st.Canaries, id) {
			size++
		}
	}
	for _, n := range in.Nodes {
		bad := n.FailedNew || st.rolledBack(n, in) || (st.allows(n.ID) && st.NodeErrors[n.ID] >= NodeErrorLimit)
		if bad && st.addFailed(n.ID) {
			changed = true
		}
	}
	if len(st.FailedNodes) > allowedFailures(st.threshold(), size) {
		st.pause(in.Now, fmt.Sprintf("%d of %d servers in wave %d (%d%%) failed, rolled back or reported errors on %s",
			len(st.FailedNodes), size, st.Wave+1, st.waves()[st.Wave], newLabel(in)))
		return true, false
	}
	// The soak runs from the first server of the wave on the new version; when
	// none of the wave's servers can update (offline, auto-update off, or already
	// counted as failing within the threshold), from the wave start.
	from := st.WaveFirstNew
	if from == 0 {
		for _, id := range st.WaveNodes {
			if n, ok := byID[id]; ok && n.Online && !n.AutoOff && !contains(st.Canaries, id) && !contains(st.FailedNodes, id) {
				return changed, false // wait until the wave actually updates
			}
		}
		from = st.WaveStarted
	}
	if time.Duration(in.Now-from)*time.Second < st.soak() {
		return changed, false
	}
	st.startWave(st.Wave+1, in, byID)
	return true, true
}

func (st *RolloutState) pause(now int64, reason string) {
	if st.Phase != PhasePaused {
		st.PausedPhase = st.Phase
	}
	st.Phase, st.PausedReason, st.PausedAt = PhasePaused, reason, now
}

// allows reports whether node may be updated automatically now.
func (st *RolloutState) allows(nodeID string) bool {
	switch st.Phase {
	case PhaseOpen, "":
		return true
	case PhaseCanary:
		return contains(st.Canaries, nodeID)
	case PhaseWave:
		return contains(st.Canaries, nodeID) || contains(st.WaveNodes, nodeID)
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

// RolloutView is the admin-facing snapshot of the rollout. Fields up to Healthy
// are what older panels read; the rest are optional additions.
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

	SoakMinutes      int            `json:"soak_minutes"`
	AutoPickCanary   bool           `json:"auto_pick_canary"`
	WaitingForCanary bool           `json:"waiting_for_canary"` // canary stage with no canary: the admin must flag one (or allow auto-pick)
	Waves            []int          `json:"waves"`
	Wave             *int           `json:"wave,omitempty"` // current wave (0-based) while phase is "wave"
	WaveStarted      int64          `json:"wave_started,omitempty"`
	WaveNodes        int            `json:"wave_nodes"` // servers allowed by the waves so far (canaries not counted)
	ErrorThreshold   float64        `json:"error_threshold"`
	FailedNodes      []string       `json:"failed_nodes"`
	Failures         map[string]int `json:"failures"` // release id -> failing servers (current release)
	PausedPhase      string         `json:"paused_phase,omitempty"`
}

// DisabledRolloutView is the view when the staged rollout is off.
func DisabledRolloutView() RolloutView {
	return RolloutView{
		Phase: PhaseOpen, SoakSeconds: DefaultSoakSeconds, SoakMinutes: DefaultSoakSeconds / 60,
		CanaryNodes: []string{}, Canaries: []string{}, Healthy: map[string]int64{},
		Waves: append([]int{}, DefaultWaves...), ErrorThreshold: DefaultErrorThreshold,
		FailedNodes: []string{}, Failures: map[string]int{},
	}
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

// rolloutStepLocked advances the state and reports whether more servers may
// update now. Callers hold s.mu and call persist/CheckAll afterwards.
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
// the updates of the newly allowed servers. Run calls it every BusyRetry.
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

// NoteNodeError records an error a server reported (agent crash, failed health
// check, ...) while it runs the release under rollout. Once a server reported
// NodeErrorLimit errors during the soak it counts as failing: a canary pauses
// the release, in a wave it counts toward the error threshold. Errors from
// servers not yet on the new version are ignored.
func (s *Scheduler) NoteNodeError(nodeID string) {
	r, ok := s.release()
	if !ok || nodeID == "" {
		return
	}
	s.mu.Lock()
	st := s.rollout
	if st == nil || (st.Phase != PhaseCanary && st.Phase != PhaseWave) || st.ReleaseID != ReleaseID(r.Manifest) ||
		st.Updated[nodeID] == 0 || !st.allows(nodeID) {
		s.mu.Unlock()
		return
	}
	if st.NodeErrors == nil {
		st.NodeErrors = map[string]int{}
	}
	if st.NodeErrors[nodeID] < 1000 {
		st.NodeErrors[nodeID]++
	}
	s.rdirty = true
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
		return DisabledRolloutView()
	}
	st := s.rollout
	v := RolloutView{
		Enabled: true, ReleaseID: st.ReleaseID, Phase: st.Phase, PausedReason: st.PausedReason, PausedAt: st.PausedAt,
		SoakSeconds: int(st.soak() / time.Second), CanaryNodes: append([]string{}, st.CanaryNodes...),
		Canaries: append([]string{}, st.Canaries...), Healthy: map[string]int64{},
		SoakMinutes: int(st.soak() / time.Minute), AutoPickCanary: st.AutoPickCanary,
		Waves: st.waves(), ErrorThreshold: st.threshold(), WaveNodes: len(st.WaveNodes),
		FailedNodes: append([]string{}, st.FailedNodes...), Failures: map[string]int{},
		PausedPhase: st.PausedPhase,
	}
	for k, t := range st.Healthy {
		v.Healthy[k] = t
	}
	if v.Phase == "" {
		v.Phase = PhaseOpen
	}
	if v.Phase == PhaseWave || (v.Phase == PhasePaused && st.PausedPhase == PhaseWave) {
		w := st.Wave
		v.Wave, v.WaveStarted = &w, st.WaveStarted
	}
	if v.Phase == PhaseCanary && len(st.Canaries) == 0 && len(st.CanaryNodes) == 0 && !st.AutoPickCanary {
		v.WaitingForCanary = true
	}
	if st.ReleaseID != "" && len(st.FailedNodes) > 0 {
		v.Failures[st.ReleaseID] = len(st.FailedNodes)
	}
	return v
}

// RolloutPolicy is a change of the rollout settings; nil fields keep the current value.
type RolloutPolicy struct {
	SoakSeconds    int // <= 0 keeps the current value
	CanaryNodes    *[]string
	AutoPickCanary *bool
	Waves          *[]int   // empty = default waves
	ErrorThreshold *float64 // 0 = default
}

// ConfigureRollout sets the soak time and the admin-flagged canary servers.
// soakSeconds <= 0 keeps the current value.
func (s *Scheduler) ConfigureRollout(soakSeconds int, canaryNodes []string) error {
	if canaryNodes == nil {
		canaryNodes = []string{}
	}
	return s.ConfigureRolloutPolicy(RolloutPolicy{SoakSeconds: soakSeconds, CanaryNodes: &canaryNodes})
}

// ConfigureRolloutPolicy changes the rollout settings.
func (s *Scheduler) ConfigureRolloutPolicy(p RolloutPolicy) error {
	if p.SoakSeconds > 7*24*3600 {
		return ErrBadRollout
	}
	var clean []string
	if p.CanaryNodes != nil {
		if len(*p.CanaryNodes) > maxCanaryFlags {
			return ErrBadRollout
		}
		seen := map[string]bool{}
		clean = []string{}
		for _, id := range *p.CanaryNodes {
			if id == "" || len(id) > 128 || seen[id] {
				continue
			}
			seen[id] = true
			clean = append(clean, id)
		}
	}
	var waves []int
	if p.Waves != nil {
		if len(*p.Waves) > maxWaves {
			return ErrBadRollout
		}
		for _, w := range *p.Waves {
			if w < 1 || w > 100 {
				return ErrBadRollout
			}
		}
		waves = normWaves(*p.Waves)
	}
	if p.ErrorThreshold != nil && (*p.ErrorThreshold < 0 || *p.ErrorThreshold > 10000 || math.IsNaN(*p.ErrorThreshold)) {
		return ErrBadRollout
	}
	s.mu.Lock()
	if s.rollout == nil {
		s.mu.Unlock()
		return ErrBadRollout
	}
	st := s.rollout
	if p.SoakSeconds > 0 {
		st.SoakSeconds = p.SoakSeconds
	}
	if p.CanaryNodes != nil {
		st.CanaryNodes = clean
	}
	if p.AutoPickCanary != nil {
		st.AutoPickCanary = *p.AutoPickCanary
	}
	if p.Waves != nil {
		st.Waves = waves
		if st.Phase == PhaseWave && st.Wave >= len(st.waves()) {
			st.Wave = len(st.waves()) - 1
		}
	}
	if p.ErrorThreshold != nil {
		st.ErrorThreshold = *p.ErrorThreshold
	}
	s.rdirty = true
	s.mu.Unlock()
	s.RolloutTick()
	s.persist()
	s.CheckAll()
	return nil
}

// ResumeRollout retries a paused release: the failure marks of the canaries
// and of the failing servers are cleared and the paused stage starts over
// (the canary soak, or the soak of the current wave).
func (s *Scheduler) ResumeRollout() error {
	s.mu.Lock()
	st := s.rollout
	if st == nil || st.Phase != PhasePaused {
		s.mu.Unlock()
		return ErrNotPaused
	}
	retry := append([]string(nil), st.Canaries...)
	for _, id := range st.FailedNodes {
		if !contains(retry, id) {
			retry = append(retry, id)
		}
	}
	for k := range s.failed {
		if contains(retry, k.nodeID) {
			delete(s.failed, k)
		}
	}
	type owner struct{ user, node string }
	var clear []owner
	for _, id := range retry {
		delete(s.results, id)
		delete(st.Updated, id) // a retried server is judged again from its next update
		if info, ok := s.known[id]; ok {
			clear = append(clear, owner{info.userID, id})
		}
	}
	st.FailedNodes, st.NodeErrors = nil, nil
	st.PausedReason, st.PausedAt = "", 0
	if st.PausedPhase == PhaseWave && len(st.WaveNodes) > 0 {
		st.Phase = PhaseWave
		st.WaveStarted, st.WaveFirstNew = s.clock().Unix(), 0
	} else {
		st.Phase = PhaseCanary
		st.Healthy = map[string]int64{}
		if len(st.CanaryNodes) == 0 {
			st.Canaries = nil // pick again (when allowed)
		}
	}
	st.PausedPhase = ""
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

// SkipRollout opens the current release for everyone now (canary, wave or paused).
func (s *Scheduler) SkipRollout() error {
	s.mu.Lock()
	st := s.rollout
	if st == nil || st.Phase == PhaseOpen || st.Phase == "" {
		s.mu.Unlock()
		return ErrBadRollout
	}
	st.Phase, st.PausedReason, st.PausedAt, st.PausedPhase = PhaseOpen, "", 0, ""
	st.markDone(st.ReleaseID)
	s.rdirty = true
	s.mu.Unlock()
	s.persist()
	s.CheckAll()
	return nil
}

// ForgetNode drops a deleted server from the flagged canaries (a server that no longer exists can
// never get healthy and would hold every release at the canary stage).
// It also forgets the server's progress in the current release (health, errors, failure) and lifts a
// pause that only this server caused. When it was the only flagged canary and auto-pick is off,
// the release waits for the admin to flag another one (Rollout shows the canary phase with none).
func (s *Scheduler) ForgetNode(nodeID string) {
	s.mu.Lock()
	st := s.rollout
	if st == nil {
		s.mu.Unlock()
		return
	}
	without := func(ids []string) ([]string, bool) {
		if !contains(ids, nodeID) {
			return ids, false
		}
		keep := make([]string, 0, len(ids))
		for _, id := range ids {
			if id != nodeID {
				keep = append(keep, id)
			}
		}
		return keep, true
	}
	changed := false
	var c bool
	if st.CanaryNodes, c = without(st.CanaryNodes); c {
		changed = true
	}
	if st.Canaries, c = without(st.Canaries); c {
		changed = true
	}
	if st.WaveNodes, c = without(st.WaveNodes); c {
		changed = true
	}
	wasFailed := contains(st.FailedNodes, nodeID)
	if st.FailedNodes, c = without(st.FailedNodes); c {
		changed = true
	}
	if _, ok := st.Healthy[nodeID]; ok {
		delete(st.Healthy, nodeID)
		changed = true
	}
	if _, ok := st.NodeErrors[nodeID]; ok {
		delete(st.NodeErrors, nodeID)
		changed = true
	}
	if _, ok := st.Updated[nodeID]; ok {
		delete(st.Updated, nodeID)
		changed = true
	}
	// paused because of this server alone: carry on where the rollout was
	if st.Phase == PhasePaused && wasFailed && len(st.FailedNodes) == 0 && strings.Contains(st.PausedReason, nodeID) {
		st.Phase = st.PausedPhase
		if st.Phase == "" {
			st.Phase = PhaseCanary
		}
		st.PausedPhase, st.PausedReason, st.PausedAt = "", "", 0
		changed = true
	}
	if !changed {
		s.mu.Unlock()
		return
	}
	s.rdirty = true
	s.mu.Unlock()
	s.RolloutTick()
	s.persist() // RolloutTick does not save when there is no release
}
