package linkhub

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func (f *pvFix) sessStore(t *testing.T) contracts.PVSessionStore {
	t.Helper()
	ss, ok := f.pv.(contracts.PVSessionStore)
	if !ok {
		t.Fatal("no PVSessionStore")
	}
	return ss
}

func sessReport(items ...[3]any) map[string]any {
	var out []map[string]any
	for _, it := range items {
		out = append(out, map[string]any{"origin_blind": it[0], "status": it[1], "captured_at": it[2]})
	}
	return map[string]any{"fresh": 1, "expiring": 0, "expired": 0, "items": out}
}

func TestPVSessionsFrameStoresStatusPerNode(t *testing.T) {
	f := newPVFix(t)
	ws := f.connect(t)
	ss := f.sessStore(t)
	a, b := SiteHash("https://a.example"), SiteHash("https://b.example")
	pvSend(t, ws, "s1", wire.FramePVSessions, sessReport(
		[3]any{a, "fresh", 100}, [3]any{b, "expired", 90},
		[3]any{"not-a-hash", "fresh", 1},          // invalid id: dropped
		[3]any{SiteHash("https://c"), "weird", 1}, // invalid status: dropped
	))
	waitFor(t, "health rows", func() bool { r, _ := ss.PVListSessionHealth(f.ctx, f.user.ID); return len(r) == 2 })
	rows, _ := ss.PVListSessionHealth(f.ctx, f.user.ID)
	if rows[0].BlindSite != a || rows[0].Status != "fresh" || rows[0].NodeID != f.node.ID || rows[0].CapturedAt != 100 || rows[1].Status != "expired" {
		t.Fatalf("%+v", rows)
	}
	// A new report replaces the node's rows (a forgotten session disappears).
	pvSend(t, ws, "s2", wire.FramePVSessions, sessReport([3]any{b, "expiring", 95}))
	waitFor(t, "replaced", func() bool {
		r, _ := ss.PVListSessionHealth(f.ctx, f.user.ID)
		return len(r) == 1 && r[0].Status == "expiring"
	})
	// pv.state carries the same report.
	pvSend(t, ws, "s3", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 0, "sessions": sessReport([3]any{a, "fresh", 200})})
	waitFor(t, "from pv.state", func() bool {
		r, _ := ss.PVListSessionHealth(f.ctx, f.user.ID)
		return len(r) == 1 && r[0].BlindSite == a
	})
	// The frame carries hashes and statuses only: nothing else is stored.
	if strings.Contains(strings.ToLower(contractsDump(rows)), "cookie") {
		t.Fatal("cookie data in health rows")
	}
}

func contractsDump(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestPVRefreshRequestReachesHandler(t *testing.T) {
	f := newPVFix(t)
	var mu sync.Mutex
	var got []wire.PVRefreshRequest
	var gotUser, gotNode string
	f.hub.SetPVRefreshHandler(func(_ context.Context, userID, nodeID string, req wire.PVRefreshRequest) {
		mu.Lock()
		defer mu.Unlock()
		got, gotUser, gotNode = append(got, req), userID, nodeID
	})
	ws := f.connect(t)
	site := SiteHash("https://shop.example")
	pvSend(t, ws, "r1", wire.FramePVRefreshRequest, wire.PVRefreshRequest{OriginBlind: site, Origin: "https://shop.example", Label: "Shop"})
	pvSend(t, ws, "r2", wire.FramePVRefreshRequest, wire.PVRefreshRequest{OriginBlind: "bad", Origin: "https://shop.example", Label: "Shop"})
	pvSend(t, ws, "r3", wire.FramePVRefreshRequest, wire.PVRefreshRequest{OriginBlind: site, Origin: "", Label: "Shop"})
	waitFor(t, "handler", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) >= 1 })
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Label != "Shop" || gotUser != f.user.ID || gotNode != f.node.ID {
		t.Fatalf("%+v %s %s", got, gotUser, gotNode)
	}
}

func TestPVSitesPushedWithOwnerNameAndForget(t *testing.T) {
	f := newPVFix(t)
	ss := f.sessStore(t)
	site := SiteHash("https://shop.example")
	if err := ss.PVPutSite(f.ctx, f.user.ID, contracts.PVSite{BlindSite: site, SingleSession: true, OwnerNode: f.node.ID}, 1); err != nil {
		t.Fatal(err)
	}
	ws := f.connect(t)
	// The node says hello with its state: the rules arrive before anything else.
	pvSend(t, ws, "st", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 0})
	fr := nextPV(t, ws)
	var sites wire.PVSitesData
	_ = json.Unmarshal(fr.Data, &sites)
	if fr.Type != wire.FramePVSites || len(sites.Sites) != 1 || sites.Sites[0].OriginBlind != site || !sites.Sites[0].SingleSession ||
		sites.Sites[0].OwnerNode != f.node.ID || sites.Sites[0].OwnerName != f.node.Name {
		t.Fatalf("%s %+v", fr.Type, sites)
	}
	ack(t, ws, fr, true, "", "")

	// A policy change is pushed to every connected server.
	if err := ss.PVPutSite(f.ctx, f.user.ID, contracts.PVSite{BlindSite: site}, 2); err != nil {
		t.Fatal(err)
	}
	f.hub.PVPushSites(f.ctx, f.user.ID, "")
	fr = nextPV(t, ws)
	_ = json.Unmarshal(fr.Data, &sites)
	if fr.Type != wire.FramePVSites || len(sites.Sites) != 0 {
		t.Fatalf("%s %s", fr.Type, fr.Data)
	}
	ack(t, ws, fr, true, "", "")

	// Forget: every server is told to delete the saved session.
	f.hub.PVForgetSession(f.ctx, f.user.ID, site)
	fr = nextPV(t, ws)
	var fg wire.PVSessionForgetData
	_ = json.Unmarshal(fr.Data, &fg)
	if fr.Type != wire.FramePVSessionForget || fg.OriginBlind != site {
		t.Fatalf("%s %s", fr.Type, fr.Data)
	}
	ack(t, ws, fr, true, "", "")
}

func TestPVSitesOnStateOnlyWhenNeeded(t *testing.T) {
	f := newPVFix(t)
	ws := f.connect(t)
	// The node still holds rules the user removed while it was offline: it gets the (empty) table.
	pvSend(t, ws, "s2", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 0, "site_rules": 2})
	fr := nextPV(t, ws)
	var sites wire.PVSitesData
	_ = json.Unmarshal(fr.Data, &sites)
	if fr.Type != wire.FramePVSites || len(sites.Sites) != 0 {
		t.Fatalf("%s %s", fr.Type, fr.Data)
	}
	ack(t, ws, fr, true, "", "")
	// No rules and the node holds none: silence (older flows stay untouched).
	pvSend(t, ws, "s1", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 0})
	noPV(t, ws, 200*time.Millisecond)
}
