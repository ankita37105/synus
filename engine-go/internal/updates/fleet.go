package updates

// fleet.go: a read-only snapshot of the scheduler's per-node state for the
// admin fleet page (GET /api/admin/releases/fleet). It never changes the
// scheduler, the queue or the rollout state.

import (
	"sort"

	"github.com/synus/hub/internal/wire"
)

// FleetTarget is what the hub currently rolls out.
type FleetTarget struct {
	Have         bool   // a release is published
	ReleaseID    string // agent__link
	AgentVersion string
	LinkVersion  string
	Pinned       bool   // an admin pinned or rolled back to this release
	InstallerSHA string // sha256 of the served install.sh ("" = installer gate off or none)
}

// FleetNode is the scheduler's live view of one node.
type FleetNode struct {
	NodeID string
	UserID string
	Known  bool // said hello since the hub started and is still tracked

	AgentVersion string
	LinkVersion  string
	HostSHA      string // installer the node last applied ("" = unknown)
	Arch         string
	HostGate     bool // the link lets the hub gate its installer updates

	AutoOff bool // the owner turned automatic updates off (as of the last check)

	Active        string // component updating now ("" = none)
	ActiveVersion string
	Queued        []string // components waiting for a slot or for the node's run to end
	WaitingBusy   bool     // a queued update waits for a run to end

	Failed  map[string]string // component -> version remembered as failed
	Results []Result          // last result per component, sorted by component

	Canary         bool  // in the canary set of the current release
	CanaryFlagged  bool  // flagged as canary by an admin
	HealthySince   int64 // canary healthy on the new version since (unix; 0 = not yet)
	RolloutAllowed bool  // the staged rollout lets it update automatically now
	RolloutFailed  bool  // counted as failing for the current release
	NodeErrors     int   // errors it reported on the new version

	HostHold string // why the installer is not updated now ("" = allowed/unknown; see HostHold*)
}

// Fleet returns the current target and the scheduler's view of every node it
// knows about (connected nodes, plus nodes with a remembered result, failure
// or job).
func (s *Scheduler) Fleet() (FleetTarget, map[string]FleetNode) {
	r, haveRel := s.release()
	want, wantOn := s.hostWant()

	var t FleetTarget
	if haveRel {
		t = FleetTarget{
			Have: true, ReleaseID: ReleaseID(r.Manifest), AgentVersion: r.Manifest.Agent.Version,
			LinkVersion: r.Manifest.Link.Version, Pinned: r.Pinned,
		}
	}
	if wantOn {
		t.InstallerSHA = want
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]FleetNode{}
	get := func(id string) FleetNode {
		if n, ok := out[id]; ok {
			return n
		}
		return FleetNode{NodeID: id}
	}
	for id, info := range s.known {
		n := get(id)
		n.Known, n.UserID = true, info.userID
		n.AgentVersion, n.LinkVersion, n.HostSHA, n.Arch = info.AgentVersion, info.LinkVersion, info.HostSHA, info.Arch
		n.HostGate = wire.HasCap(info.Caps, CapHostUpdateGate)
		n.AutoOff = s.autoOff[id]
		out[id] = n
	}
	for id, j := range s.active {
		n := get(id)
		if n.UserID == "" {
			n.UserID = j.userID
		}
		n.Active, n.ActiveVersion = j.component, j.version
		out[id] = n
	}
	for _, j := range s.queue {
		n := get(j.nodeID)
		if n.UserID == "" {
			n.UserID = j.userID
		}
		n.Queued = append(n.Queued, j.component)
		n.WaitingBusy = n.WaitingBusy || j.toldBusy
		out[j.nodeID] = n
	}
	for k := range s.failed {
		n := get(k.nodeID)
		if n.Failed == nil {
			n.Failed = map[string]string{}
		}
		n.Failed[k.component] = k.version
		out[k.nodeID] = n
	}
	for id, f := range s.host.failed {
		n := get(id)
		if n.Failed == nil {
			n.Failed = map[string]string{}
		}
		n.Failed[ComponentHost] = short(f)
		out[id] = n
	}
	for id, m := range s.results {
		n := get(id)
		for _, res := range m {
			n.Results = append(n.Results, res)
		}
		sort.Slice(n.Results, func(i, j int) bool { return n.Results[i].Component < n.Results[j].Component })
		out[id] = n
	}

	st := s.rollout
	if st != nil {
		for _, id := range st.Canaries {
			n := get(id)
			n.Canary = true
			out[id] = n
		}
		for _, id := range st.CanaryNodes {
			n := get(id)
			n.CanaryFlagged = true
			out[id] = n
		}
		for _, id := range st.FailedNodes {
			n := get(id)
			n.RolloutFailed = true
			out[id] = n
		}
	}
	for id, n := range out {
		n.RolloutAllowed = st == nil || st.allows(id)
		if st != nil {
			n.HealthySince = st.Healthy[id]
			n.NodeErrors = st.NodeErrors[id]
		}
		if info, ok := s.known[id]; ok && wantOn && n.HostGate {
			n.HostHold = s.hostReasonLocked(id, info, want, r, haveRel, !n.AutoOff, !n.RolloutAllowed)
		}
		out[id] = n
	}
	return t, out
}
