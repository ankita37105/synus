package httpapi

// GET /api/admin/releases/fleet: read-only fleet view for the admin Releases
// page. Per server: owner, reported agent / link / installer versions, what
// the update scheduler is doing with it, the last update error and its canary
// status. It aggregates the stored nodes (every server, also offline ones)
// with the scheduler's live state (updates.Scheduler.Fleet) and changes
// nothing. The actions (rollback, pin, resume, skip, canary flags) use the
// existing /api/admin/releases/* routes.
//
//	?filter=outdated|failed|canary|updating|offline  (optional, server-side filter)
//
// Like the rest of the admin console it returns no secrets, tokens, keys or
// install logs; the last error is the scheduler's fixed-vocabulary message or
// the stored install error code line.

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/updates"
)

const (
	fleetMaxUsers = 5000 // users scanned for nodes (pages of fleetPage)
	fleetMaxNodes = 5000
	fleetPage     = 200
	fleetTimeout  = 15 * time.Second
	fleetShortSHA = 12
)

// Update states of a fleet row.
const (
	fleetUpToDate    = "up_to_date"
	fleetOutdated    = "outdated"
	fleetUpdating    = "updating"
	fleetQueued      = "queued"
	fleetWaitingBusy = "waiting_busy"
	fleetFailed      = "failed"
	fleetHeld        = "held" // staged rollout: not this server's turn yet
	fleetAutoOff     = "auto_off"
	fleetUnknown     = "unknown" // never reported its versions
)

type fleetOutdatedView struct {
	Agent     bool `json:"agent"`
	Link      bool `json:"link"`
	Installer bool `json:"installer"`
}

type fleetResultView struct {
	Component  string `json:"component"`
	Version    string `json:"version"`
	OK         bool   `json:"ok"`
	Code       string `json:"code,omitempty"`
	RolledBack bool   `json:"rolled_back,omitempty"`
	Message    string `json:"message"`
	At         int64  `json:"at"`
}

type fleetNodeView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	UserID    string `json:"user_id"`
	UserEmail string `json:"user_email"`
	Online    bool   `json:"online"`
	Status    string `json:"status"`
	LastSeen  int64  `json:"last_seen,omitempty"`
	OS        string `json:"os,omitempty"`
	Arch      string `json:"arch,omitempty"`

	AgentVersion string `json:"agent_version"`
	LinkVersion  string `json:"link_version"`
	// InstallerVersion is the short sha256 of the installer the server last applied ("" = unknown).
	InstallerVersion string            `json:"installer_version"`
	Outdated         fleetOutdatedView `json:"outdated"`

	UpdateState     string `json:"update_state"`
	UpdateComponent string `json:"update_component,omitempty"` // component updating or queued
	UpdateVersion   string `json:"update_version,omitempty"`
	InstallerHold   string `json:"installer_hold,omitempty"`

	LastError     string            `json:"last_error,omitempty"`
	LastErrorCode string            `json:"last_error_code,omitempty"`
	LastErrorAt   int64             `json:"last_error_at,omitempty"`
	Failed        map[string]string `json:"failed"` // component -> version that failed on this server
	Results       []fleetResultView `json:"results"`

	Canary         bool  `json:"canary"`         // in the canary set of the current release
	CanaryFlagged  bool  `json:"canary_flagged"` // flagged by an admin
	CanaryHealthy  int64 `json:"canary_healthy_since,omitempty"`
	RolloutAllowed bool  `json:"rollout_allowed"`
	RolloutFailed  bool  `json:"rollout_failed"`
	AutoUpdate     bool  `json:"auto_update"`
}

type fleetTargetView struct {
	Available        bool   `json:"available"`
	ReleaseID        string `json:"release_id"`
	AgentVersion     string `json:"agent_version"`
	LinkVersion      string `json:"link_version"`
	InstallerVersion string `json:"installer_version"`
	Pinned           bool   `json:"pinned"`
}

type fleetCounts struct {
	Total    int `json:"total"`
	Online   int `json:"online"`
	Outdated int `json:"outdated"`
	Failed   int `json:"failed"`
	Updating int `json:"updating"`
	Canary   int `json:"canary"`
}

func shortSHA(s string) string {
	if len(s) > fleetShortSHA {
		return s[:fleetShortSHA]
	}
	return s
}

// handleAdminFleet is GET /api/admin/releases/fleet.
func (s *server) handleAdminFleet(w http.ResponseWriter, r *http.Request) {
	filter := strings.TrimSpace(r.URL.Query().Get("filter"))
	switch filter {
	case "", "all", "outdated", "failed", "canary", "updating", "offline":
	default:
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "filter must be outdated, failed, canary, updating or offline")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), fleetTimeout)
	defer cancel()

	stored, emails, truncated, err := s.fleetStoredNodes(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not list servers")
		return
	}
	var (
		target updates.FleetTarget
		live   map[string]updates.FleetNode
		ro     = updates.DisabledRolloutView()
	)
	if s.updates != nil {
		target, live = s.updates.Fleet()
		ro = s.updates.Rollout()
	} else if rel, err := s.loadRelease(); err == nil {
		target = updates.FleetTarget{
			Have: true, ReleaseID: updates.ReleaseID(rel.Manifest), AgentVersion: rel.Manifest.Agent.Version,
			LinkVersion: rel.Manifest.Link.Version, Pinned: rel.Pinned,
		}
	}
	online := func(id string) bool { return s.deps.Link != nil && s.deps.Link.IsOnline(id) }
	rows := buildFleet(stored, emails, live, target, online)

	counts := fleetCounts{}
	out := make([]fleetNodeView, 0, len(rows))
	for _, v := range rows {
		counts.Total++
		if v.Online {
			counts.Online++
		}
		if v.Outdated.Agent || v.Outdated.Link || v.Outdated.Installer {
			counts.Outdated++
		}
		if v.UpdateState == fleetFailed {
			counts.Failed++
		}
		if v.UpdateState == fleetUpdating {
			counts.Updating++
		}
		if v.Canary || v.CanaryFlagged {
			counts.Canary++
		}
		if fleetMatches(v, filter) {
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"target": fleetTargetView{
			Available: target.Have, ReleaseID: target.ReleaseID, AgentVersion: target.AgentVersion,
			LinkVersion: target.LinkVersion, InstallerVersion: shortSHA(target.InstallerSHA), Pinned: target.Pinned,
		},
		"rollout":   ro,
		"counts":    counts,
		"nodes":     out,
		"truncated": truncated,
	})
}

func fleetMatches(v fleetNodeView, filter string) bool {
	switch filter {
	case "outdated":
		return v.Outdated.Agent || v.Outdated.Link || v.Outdated.Installer
	case "failed":
		return v.UpdateState == fleetFailed || v.RolloutFailed || v.LastError != ""
	case "canary":
		return v.Canary || v.CanaryFlagged
	case "updating":
		return v.UpdateState == fleetUpdating || v.UpdateState == fleetQueued || v.UpdateState == fleetWaitingBusy
	case "offline":
		return !v.Online
	}
	return true
}

// fleetStoredNodes lists every stored node by walking the admin user list
// (the stores have no cross-user node listing). Without an account store it
// returns nothing (the scheduler's live view still fills the table).
func (s *server) fleetStoredNodes(ctx context.Context) ([]contracts.Node, map[string]string, bool, error) {
	emails := map[string]string{}
	if s.acct == nil {
		return nil, emails, false, nil
	}
	var nodes []contracts.Node
	truncated := false
	for offset := 0; offset < fleetMaxUsers; offset += fleetPage {
		us, total, err := s.acct.AdminListUsers(ctx, "", fleetPage, offset)
		if err != nil {
			return nil, nil, false, err
		}
		for _, u := range us {
			emails[u.ID] = u.Email
			if u.Nodes == 0 {
				continue
			}
			ns, err := s.deps.Store.ListNodes(ctx, u.ID)
			if err != nil {
				return nil, nil, false, err
			}
			for _, n := range ns {
				if len(nodes) >= fleetMaxNodes {
					return nodes, emails, true, nil
				}
				nodes = append(nodes, n)
			}
		}
		if len(us) < fleetPage || offset+len(us) >= total {
			return nodes, emails, false, nil
		}
		if offset+fleetPage >= fleetMaxUsers {
			truncated = true
		}
	}
	return nodes, emails, truncated, nil
}

// buildFleet merges the stored nodes with the scheduler's live state. Nodes the
// scheduler knows but the store did not return (truncated list, no account
// store) are added from the live view alone.
func buildFleet(stored []contracts.Node, emails map[string]string, live map[string]updates.FleetNode,
	t updates.FleetTarget, online func(string) bool) []fleetNodeView {
	seen := map[string]bool{}
	rows := make([]fleetNodeView, 0, len(stored)+len(live))
	for _, n := range stored {
		seen[n.ID] = true
		l, ok := live[n.ID]
		rows = append(rows, fleetRow(&n, l, ok, emails[n.UserID], t, online(n.ID)))
	}
	for id, l := range live {
		if seen[id] || !l.Known {
			continue
		}
		rows = append(rows, fleetRow(nil, l, true, emails[l.UserID], t, online(id)))
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].UserEmail != rows[j].UserEmail {
			return rows[i].UserEmail < rows[j].UserEmail
		}
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].ID < rows[j].ID
	})
	return rows
}

func fleetRow(n *contracts.Node, l updates.FleetNode, haveLive bool, email string, t updates.FleetTarget, isOnline bool) fleetNodeView {
	v := fleetNodeView{Failed: map[string]string{}, Results: []fleetResultView{}, AutoUpdate: true, RolloutAllowed: true}
	if n != nil {
		v.ID, v.Name, v.UserID, v.Status = n.ID, n.Name, n.UserID, n.Status
		v.OS, v.Arch = n.OS, n.Arch
		v.AgentVersion, v.LinkVersion = n.AgentVersion, n.LinkVersion
		if !n.LastSeen.IsZero() {
			v.LastSeen = n.LastSeen.Unix()
		}
		for c, ver := range n.UpdateFailed {
			v.Failed[c] = ver
		}
		if n.InstallError != "" {
			v.LastError = n.InstallError
			if i := strings.IndexByte(n.InstallError, ':'); i > 0 {
				v.LastErrorCode = strings.TrimSpace(n.InstallError[:i])
			}
			if !n.InstallAt.IsZero() {
				v.LastErrorAt = n.InstallAt.Unix()
			}
		}
	} else {
		v.ID, v.UserID = l.NodeID, l.UserID
	}
	v.UserEmail = email
	v.Online = isOnline
	if v.Status == "" || (v.Status == contracts.NodeStatusOnline && !isOnline) {
		if isOnline {
			v.Status = contracts.NodeStatusOnline
		} else {
			v.Status = contracts.NodeStatusOffline
		}
	}

	if haveLive {
		if l.Known { // the last hello is fresher than the stored row
			if l.AgentVersion != "" {
				v.AgentVersion = l.AgentVersion
			}
			if l.LinkVersion != "" {
				v.LinkVersion = l.LinkVersion
			}
			if l.Arch != "" && v.Arch == "" {
				v.Arch = l.Arch
			}
		}
		v.InstallerVersion = shortSHA(l.HostSHA)
		v.InstallerHold = l.HostHold
		for c, ver := range l.Failed {
			v.Failed[c] = ver
		}
		for _, res := range l.Results {
			v.Results = append(v.Results, fleetResultView{
				Component: res.Component, Version: res.Version, OK: res.OK, Code: res.Code,
				RolledBack: res.RolledBack, Message: res.Message, At: res.At,
			})
			if !res.OK && !res.Lost && res.At >= v.LastErrorAt {
				v.LastError, v.LastErrorCode, v.LastErrorAt = res.Message, res.Code, res.At
			}
		}
		v.Canary, v.CanaryFlagged, v.CanaryHealthy = l.Canary, l.CanaryFlagged, l.HealthySince
		v.RolloutAllowed, v.RolloutFailed = l.RolloutAllowed, l.RolloutFailed
		v.AutoUpdate = !l.AutoOff
	}

	v.Outdated = fleetOutdatedView{
		Agent:     t.AgentVersion != "" && v.AgentVersion != "" && v.AgentVersion != t.AgentVersion,
		Link:      t.LinkVersion != "" && v.LinkVersion != "" && v.LinkVersion != t.LinkVersion,
		Installer: t.InstallerSHA != "" && l.HostSHA != "" && l.HostSHA != t.InstallerSHA,
	}
	failedTarget := (t.AgentVersion != "" && v.Failed[updates.ComponentAgent] == t.AgentVersion) ||
		(t.LinkVersion != "" && v.Failed[updates.ComponentLink] == t.LinkVersion) ||
		(t.InstallerSHA != "" && v.Failed[updates.ComponentHost] == shortSHA(t.InstallerSHA))
	outdated := v.Outdated.Agent || v.Outdated.Link || v.Outdated.Installer

	switch {
	case l.Active != "":
		v.UpdateState, v.UpdateComponent, v.UpdateVersion = fleetUpdating, l.Active, l.ActiveVersion
	case len(l.Queued) > 0:
		v.UpdateState, v.UpdateComponent = fleetQueued, l.Queued[0]
		if l.WaitingBusy {
			v.UpdateState = fleetWaitingBusy
		}
	case v.Status == contracts.NodeStatusUpdating && isOnline:
		v.UpdateState = fleetUpdating
	case outdated && (failedTarget || v.RolloutFailed):
		v.UpdateState = fleetFailed
	case v.RolloutFailed:
		v.UpdateState = fleetFailed
	case v.AgentVersion == "" && v.LinkVersion == "":
		v.UpdateState = fleetUnknown
	case !outdated:
		v.UpdateState = fleetUpToDate
	case !v.AutoUpdate:
		v.UpdateState = fleetAutoOff
	case !v.RolloutAllowed:
		v.UpdateState = fleetHeld
	default:
		v.UpdateState = fleetOutdated
	}
	return v
}
