package httpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/updates"
)

func TestAdminFleetRoute(t *testing.T) {
	a := newAcctHarness(t)
	ctx := context.Background()
	adm := a.register("adm@example.com")
	user := a.register("user@example.com")
	uid := a.uid(user)
	n, err := a.st.CreateNode(ctx, contracts.Node{UserID: uid, Name: "vps", Status: contracts.NodeStatusOffline})
	if err != nil {
		t.Fatal(err)
	}
	av, lv := "1.0", "0.9"
	failed := map[string]string{"agent": "2.0"}
	if _, err := a.st.UpdateNode(ctx, uid, n.ID, contracts.NodePatch{AgentVersion: &av, LinkVersion: &lv, UpdateFailed: &failed}); err != nil {
		t.Fatal(err)
	}

	a.expect(a.call("GET", "/api/admin/releases/fleet", "", nil), 401, "unauthorized", "anon")
	a.expect(a.call("GET", "/api/admin/releases/fleet", user, nil), 403, "forbidden", "non-admin")
	a.expect(a.call("GET", "/api/admin/releases/fleet?filter=bogus", adm, nil), 400, "invalid_request", "bad filter")

	rec := a.call("GET", "/api/admin/releases/fleet", adm, nil)
	a.expect(rec, 200, "", "fleet")
	m := decode(t, rec)
	nodes := m["nodes"].([]any)
	if len(nodes) != 1 {
		t.Fatalf("nodes = %v", m)
	}
	row := nodes[0].(map[string]any)
	if row["id"] != n.ID || row["user_email"] != "user@example.com" || row["agent_version"] != "1.0" ||
		row["link_version"] != "0.9" || row["online"] != false {
		t.Fatalf("row = %v", row)
	}
	if row["failed"].(map[string]any)["agent"] != "2.0" {
		t.Fatalf("failed = %v", row["failed"])
	}
	for k := range row {
		if strings.Contains(k, "token") || strings.Contains(k, "pub") || strings.Contains(k, "log") || strings.Contains(k, "secret") {
			t.Errorf("fleet row leaks %q", k)
		}
	}
	if c := m["counts"].(map[string]any); c["total"].(float64) != 1 || c["online"].(float64) != 0 {
		t.Fatalf("counts = %v", c)
	}
	if _, ok := m["rollout"].(map[string]any); !ok {
		t.Fatalf("rollout missing: %v", m)
	}
	if m := decode(t, a.call("GET", "/api/admin/releases/fleet?filter=canary", adm, nil)); len(m["nodes"].([]any)) != 0 {
		t.Fatalf("canary filter = %v", m["nodes"])
	}
	if m := decode(t, a.call("GET", "/api/admin/releases/fleet?filter=offline", adm, nil)); len(m["nodes"].([]any)) != 1 {
		t.Fatalf("offline filter = %v", m["nodes"])
	}
}

func TestFleetRowStates(t *testing.T) {
	tg := updates.FleetTarget{Have: true, AgentVersion: "2.0", LinkVersion: "1.0", InstallerSHA: strings.Repeat("a", 64)}
	node := func(agent string) *contracts.Node {
		return &contracts.Node{ID: "n", UserID: "u", Name: "x", Status: contracts.NodeStatusOnline, AgentVersion: agent, LinkVersion: "1.0"}
	}
	cases := []struct {
		name  string
		n     *contracts.Node
		l     updates.FleetNode
		live  bool
		state string
	}{
		{"up to date", node("2.0"), updates.FleetNode{Known: true, RolloutAllowed: true, HostSHA: strings.Repeat("a", 64)}, true, fleetUpToDate},
		{"outdated", node("1.0"), updates.FleetNode{Known: true, RolloutAllowed: true}, true, fleetOutdated},
		{"held", node("1.0"), updates.FleetNode{Known: true}, true, fleetHeld},
		{"auto off", node("1.0"), updates.FleetNode{Known: true, RolloutAllowed: true, AutoOff: true}, true, fleetAutoOff},
		{"updating", node("1.0"), updates.FleetNode{Known: true, Active: "agent", ActiveVersion: "2.0"}, true, fleetUpdating},
		{"queued busy", node("1.0"), updates.FleetNode{Known: true, Queued: []string{"agent"}, WaitingBusy: true}, true, fleetWaitingBusy},
		{"failed", node("1.0"), updates.FleetNode{Known: true, RolloutAllowed: true, Failed: map[string]string{"agent": "2.0"},
			Results: []updates.Result{{Component: "agent", Version: "2.0", Code: "health_failed", Message: "failed", At: 5}}}, true, fleetFailed},
		{"installer outdated", node("2.0"), updates.FleetNode{Known: true, RolloutAllowed: true, HostSHA: strings.Repeat("b", 64)}, true, fleetOutdated},
		{"unknown", node(""), updates.FleetNode{}, false, fleetUnknown},
	}
	for _, c := range cases {
		if c.n.AgentVersion == "" {
			c.n.LinkVersion = ""
		}
		v := fleetRow(c.n, c.l, c.live, "e", tg, true)
		if v.UpdateState != c.state {
			t.Errorf("%s: state = %s, want %s (%+v)", c.name, v.UpdateState, c.state, v)
		}
		if c.name == "failed" && (v.LastErrorCode != "health_failed" || v.LastErrorAt != 5) {
			t.Errorf("failed: last error = %q %q %d", v.LastError, v.LastErrorCode, v.LastErrorAt)
		}
		if c.name == "installer outdated" && (!v.Outdated.Installer || v.InstallerVersion != strings.Repeat("b", 12)) {
			t.Errorf("installer: %+v", v)
		}
	}
	// Scheduler-only nodes (not returned by the store) still show up; untracked ones do not.
	rows := buildFleet(nil, map[string]string{"u": "e"}, map[string]updates.FleetNode{
		"a": {NodeID: "a", UserID: "u", Known: true, AgentVersion: "2.0", LinkVersion: "1.0", RolloutAllowed: true},
		"b": {NodeID: "b", CanaryFlagged: true},
	}, tg, func(string) bool { return true })
	if len(rows) != 1 || rows[0].ID != "a" || rows[0].UserEmail != "e" || rows[0].UpdateState != fleetUpToDate {
		t.Fatalf("rows = %+v", rows)
	}
}
