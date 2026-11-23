package linkhub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

var b64 = base64.RawURLEncoding

func rid() string {
	b := make([]byte, 16)
	rand.Read(b)
	return b64.EncodeToString(b)
}

func b32bytes() string {
	b := make([]byte, 32)
	rand.Read(b)
	return b64.EncodeToString(b)
}

type pvFix struct {
	*fixture
	pv  contracts.PVaultStore
	ctx context.Context
}

func newPVFix(t *testing.T) *pvFix {
	t.Helper()
	f := newFixture(t, newStore(t))
	pv, err := f.st.(contracts.PVaultProvider).PVault(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	caps := []string{wire.CapPVault}
	if _, err := f.st.UpdateNode(context.Background(), f.user.ID, f.node.ID, contracts.NodePatch{Caps: &caps}); err != nil {
		t.Fatal(err)
	}
	return &pvFix{fixture: f, pv: pv, ctx: context.Background()}
}

func (f *pvFix) setupVault(roster string, rosterTS int64) {
	f.t().Helper()
	err := f.pv.PVSetupVault(f.ctx, contracts.PVSetup{
		State:   contracts.PVState{UserID: f.user.ID, SignPub: "SP", InboxPub: "IP", CreatedAt: 1},
		Device:  contracts.PVDevice{ID: rid(), Name: "d", PubSPKI: "s"},
		Keywrap: contracts.PVKeywrap{ID: rid(), Kind: "passphrase", WrappedUVK: "w"},
	})
	if err != nil {
		f.t().Fatal(err)
	}
	if roster != "" {
		if err := f.pv.PVSetRoster(f.ctx, f.user.ID, roster, "RSIG", rosterTS, 1); err != nil {
			f.t().Fatal(err)
		}
	}
}

// t returns the *testing.T the fixture was built with (kept on the closure of Cleanup users).
func (f *pvFix) t() *testing.T { return curT }

var curT *testing.T

func (f *pvFix) item(id string, expect int64, ik string) contracts.PVItem {
	res, err := f.pv.PVWriteItem(f.ctx, f.user.ID, contracts.PVItemWrite{
		ID: id, Type: "env", ExpectVersion: expect, CT: append([]byte{1}, make([]byte, 60)...), WrappedIK: ik, Now: 2,
	})
	if err != nil {
		f.t().Fatal(err)
	}
	return res.Item
}

func (f *pvFix) grant(itemID, nodeID string, version int64) {
	if err := f.pv.PVPutGrant(f.ctx, f.user.ID, contracts.PVGrant{ItemID: itemID, NodeID: nodeID, SealedIK: b64.EncodeToString(make([]byte, 80))}, version, 2); err != nil {
		f.t().Fatal(err)
	}
}

func rosterJSON(ids ...string) string {
	var nodes []string
	for _, id := range ids {
		nodes = append(nodes, `{"fp":"A","id":"`+id+`","pub_b64":"x"}`)
	}
	return `{"inbox_pub":"IP","nodes":[` + strings.Join(nodes, ",") + `],"ts":10,"user_id":"u","v":1}`
}

func pvSend(t *testing.T, ws *websocket.Conn, id, typ string, data any) {
	t.Helper()
	d, _ := json.Marshal(data)
	b, _ := json.Marshal(wire.Frame{Type: typ, ID: id, Data: d})
	if err := ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

// nextPV reads frames until a pv.* frame arrives (hub-side push_config/ping are skipped).
func nextPV(t *testing.T, ws *websocket.Conn) wire.Frame {
	t.Helper()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, data, err := ws.Read(ctx)
		cancel()
		if err != nil {
			t.Fatalf("waiting for a pv frame: %v", err)
		}
		var f wire.Frame
		_ = json.Unmarshal(data, &f)
		if strings.HasPrefix(f.Type, "pv.") {
			return f
		}
	}
}

func noPV(t *testing.T, ws *websocket.Conn, wait time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var f wire.Frame
		_ = json.Unmarshal(data, &f)
		if strings.HasPrefix(f.Type, "pv.") {
			t.Fatalf("unexpected frame %s: %s", f.Type, f.Data)
		}
	}
}

func ack(t *testing.T, ws *websocket.Conn, f wire.Frame, ok bool, code, errText string) {
	t.Helper()
	pvSend(t, ws, "a-"+f.ID, wire.FramePVAck, wire.PVAck{RefID: f.ID, OK: ok, Code: code, Error: errText})
}

func (f *pvFix) connect(t *testing.T) *websocket.Conn {
	curT = t
	ts := f.serve(t)
	ws := dial(t, ts)
	t.Cleanup(func() { ws.CloseNow() })
	pvSend(t, ws, "h1", wire.FrameHello, map[string]any{"protocol": 2, "caps": []string{wire.CapPVault}})
	return ws
}

func (f *pvFix) grantState(t *testing.T, itemID, nodeID string) contracts.PVGrant {
	t.Helper()
	gs, err := f.pv.PVGrantsForNode(f.ctx, f.user.ID, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gs {
		if g.ItemID == itemID {
			return g
		}
	}
	t.Fatalf("no grant for %s", itemID)
	return contracts.PVGrant{}
}

func TestPVHelloStoresNodeKey(t *testing.T) {
	f := newPVFix(t)
	ws := f.connect(t)
	pub := b32bytes()
	pvSend(t, ws, "p1", wire.FramePVHello, wire.PVHello{VaultPub: pub, FP: "AAAA-BBBB", VaultdVer: "1", RosterTS: 0})
	waitFor(t, "node key", func() bool {
		ks, _ := f.pv.PVListNodeKeys(f.ctx, f.user.ID)
		return len(ks) == 1 && ks[0].VaultPub == pub && ks[0].FP == "AAAA-BBBB" && ks[0].NodeID == f.node.ID
	})
	// Garbage keys are ignored.
	pvSend(t, ws, "p2", wire.FramePVHello, wire.PVHello{VaultPub: "AAAA", FP: "X"})
	pvSend(t, ws, "p3", wire.FramePVHello, wire.PVHello{VaultPub: "bad+key/==", FP: "X"})
	time.Sleep(150 * time.Millisecond)
	ks, _ := f.pv.PVListNodeKeys(f.ctx, f.user.ID)
	if len(ks) != 1 || ks[0].VaultPub != pub {
		t.Fatalf("keys %+v", ks)
	}
}

func TestPVInboxFrameStoresSealedRows(t *testing.T) {
	f := newPVFix(t)
	ws := f.connect(t)
	id := rid()
	sealed := b64.EncodeToString([]byte("0123456789012345678901234567890123456789012345678901234567890123"))
	for i := 0; i < 3; i++ {
		pvSend(t, ws, "i", wire.FramePVInbox, wire.PVInbox{ID: id, Sealed: sealed})
	}
	pvSend(t, ws, "i2", wire.FramePVInbox, wire.PVInbox{ID: "short", Sealed: sealed})
	pvSend(t, ws, "i3", wire.FramePVInbox, wire.PVInbox{ID: rid(), Sealed: "not+base64=="})
	waitFor(t, "inbox row", func() bool { r, _ := f.pv.PVInboxList(f.ctx, f.user.ID); return len(r) >= 1 })
	time.Sleep(150 * time.Millisecond)
	rows, _ := f.pv.PVInboxList(f.ctx, f.user.ID)
	if len(rows) != 1 || rows[0].ID != id || rows[0].NodeID != f.node.ID || rows[0].Sealed != sealed {
		t.Fatalf("rows %+v", rows)
	}
}

func TestPVRedeliversRosterThenQueuedGrantsOnState(t *testing.T) {
	f := newPVFix(t)
	f.setupVault(rosterJSON(f.node.ID), 10)
	itemID := rid()
	it := f.item(itemID, 0, "ik")
	f.grant(itemID, f.node.ID, it.Version)
	staleID := rid() // the node holds an item the hub has no grant for
	ws := f.connect(t)
	pvSend(t, ws, "s1", wire.FramePVState, map[string]any{
		"items":     []map[string]any{{"item_id": staleID, "version": 4}},
		"roster_ts": 0,
	})

	// 1. roster first: puts are useless to a node without it.
	fr := nextPV(t, ws)
	if fr.Type != wire.FramePVRoster {
		t.Fatalf("first frame %s, want pv.roster", fr.Type)
	}
	var rd wire.PVRosterData
	_ = json.Unmarshal(fr.Data, &rd)
	if rd.Roster != rosterJSON(f.node.ID) || rd.Sig != "RSIG" || rd.SignPub != "SP" {
		t.Fatalf("roster frame %+v", rd)
	}
	ack(t, ws, fr, true, "", "")
	// 2. pv.inbox_pub convenience copy
	if fr = nextPV(t, ws); fr.Type != wire.FramePVInboxPub {
		t.Fatalf("got %s", fr.Type)
	}
	// 3. the queued grant
	fr = nextPV(t, ws)
	if fr.Type != wire.FramePVPut {
		t.Fatalf("got %s, want pv.put", fr.Type)
	}
	var pd wire.PVPutData
	_ = json.Unmarshal(fr.Data, &pd)
	if pd.UserID != f.user.ID || pd.ItemID != itemID || pd.Version != 1 || pd.Type != "env" || pd.CT == "" || pd.SealedIK == "" {
		t.Fatalf("put frame %+v", pd)
	}
	ack(t, ws, fr, true, "", "")
	waitFor(t, "grant applied", func() bool { return f.grantState(t, itemID, f.node.ID).State == "applied" })
	if g := f.grantState(t, itemID, f.node.ID); g.AppliedVersion != 1 {
		t.Fatalf("grant %+v", g)
	}
	// 4. the orphan record on the node is deleted.
	fr = nextPV(t, ws)
	if fr.Type != wire.FramePVDelete {
		t.Fatalf("got %s, want pv.delete", fr.Type)
	}
	var dd wire.PVDeleteData
	_ = json.Unmarshal(fr.Data, &dd)
	if dd.ItemID != staleID || dd.UserID != f.user.ID {
		t.Fatalf("delete frame %+v", dd)
	}
	ack(t, ws, fr, true, "", "")
}

func TestPVRedeliveryOnlySendsWhatTheNodeLacks(t *testing.T) {
	f := newPVFix(t)
	f.setupVault(rosterJSON(f.node.ID), 10)
	have, lacks, stale := rid(), rid(), rid()
	a := f.item(have, 0, "ik")
	f.grant(have, f.node.ID, a.Version)
	b := f.item(lacks, 0, "ik")
	f.grant(lacks, f.node.ID, b.Version)
	c := f.item(stale, 0, "ik")
	f.grant(stale, f.node.ID, c.Version)
	f.item(stale, 1, "ik") // update: the node's copy is at version 1, hub is at 2
	if err := f.pv.PVSetGrantState(f.ctx, f.user.ID, stale, f.node.ID, "applied", 1, "", 3); err != nil {
		t.Fatal(err)
	}
	ws := f.connect(t)
	// The node already has the current roster and two of the items.
	pvSend(t, ws, "s", wire.FramePVState, map[string]any{
		"items":     []map[string]any{{"item_id": have, "version": 1}, {"item_id": stale, "version": 1}},
		"roster_ts": 10,
	})
	got := map[string]int64{}
	for i := 0; i < 2; i++ {
		fr := nextPV(t, ws)
		if fr.Type != wire.FramePVPut {
			t.Fatalf("got %s", fr.Type)
		}
		var pd wire.PVPutData
		_ = json.Unmarshal(fr.Data, &pd)
		got[pd.ItemID] = pd.Version
		ack(t, ws, fr, true, "", "")
	}
	if got[lacks] != 1 || got[stale] != 2 || len(got) != 2 {
		t.Fatalf("resent %v; want only the missing and the stale item", got)
	}
	noPV(t, ws, 300*time.Millisecond)
	// The one the node already held at the current version is reconciled without a frame.
	waitFor(t, "have applied", func() bool { return f.grantState(t, have, f.node.ID).State == "applied" })
}

func TestPVRedeliverySkipsRekeyPendingGrants(t *testing.T) {
	f := newPVFix(t)
	f.setupVault(rosterJSON(f.node.ID), 10)
	id := rid()
	it := f.item(id, 0, "ik1")
	f.grant(id, f.node.ID, it.Version)
	f.item(id, 1, "ik2") // key rotated: grant now holds a stale sealed_ik
	ws := f.connect(t)
	pvSend(t, ws, "s", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 10})
	noPV(t, ws, 400*time.Millisecond)
	if g := f.grantState(t, id, f.node.ID); g.Error != contracts.PVGrantRekeyPending || g.State != "queued" {
		t.Fatalf("grant %+v", g)
	}
}

func TestPVNoPutsWhenRosterNotAccepted(t *testing.T) {
	f := newPVFix(t)
	f.setupVault(rosterJSON(f.node.ID), 10)
	id := rid()
	f.grant(id, f.node.ID, f.item(id, 0, "ik").Version)
	ws := f.connect(t)
	pvSend(t, ws, "s", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 0})
	fr := nextPV(t, ws)
	if fr.Type != wire.FramePVRoster {
		t.Fatal(fr.Type)
	}
	ack(t, ws, fr, false, "roster_invalid", "bad")
	noPV(t, ws, 400*time.Millisecond)
}

func TestPVAckFailureIsRecordedOnTheGrant(t *testing.T) {
	f := newPVFix(t)
	f.setupVault(rosterJSON(f.node.ID), 10)
	id := rid()
	f.grant(id, f.node.ID, f.item(id, 0, "ik").Version)
	ws := f.connect(t)
	pvSend(t, ws, "s", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 10})
	fr := nextPV(t, ws)
	if fr.Type != wire.FramePVPut {
		t.Fatal(fr.Type)
	}
	ack(t, ws, fr, false, "ik_open_failed", "cannot open item key")
	waitFor(t, "failed", func() bool { return f.grantState(t, id, f.node.ID).State == "failed" })
	if g := f.grantState(t, id, f.node.ID); g.Error != "ik_open_failed" || g.AppliedVersion != 0 {
		t.Fatalf("%+v", g)
	}
}

func TestPVPushItemStates(t *testing.T) {
	f := newPVFix(t)
	f.setupVault(rosterJSON(f.node.ID), 10)
	id := rid()
	f.grant(id, f.node.ID, f.item(id, 0, "ik").Version)
	// Offline: stays queued.
	st, code, err := f.hub.PVPushItem(f.ctx, f.user.ID, f.node.ID, id)
	if err != nil || st != "queued" || code != "" {
		t.Fatalf("offline: %q %q %v", st, code, err)
	}
	// Connected: the frame goes out.
	ws := f.connect(t)
	waitFor(t, "online", func() bool { return f.hub.IsOnline(f.node.ID) })
	if st, _, err := f.hub.PVPushItem(f.ctx, f.user.ID, f.node.ID, id); err != nil || st != "queued" {
		t.Fatalf("online: %q %v", st, err)
	}
	if fr := nextPV(t, ws); fr.Type != wire.FramePVPut {
		t.Fatal(fr.Type)
	}
	// A node without the capability can never take it.
	no := []string{}
	_, _ = f.st.UpdateNode(f.ctx, f.user.ID, f.node.ID, contracts.NodePatch{Caps: &no})
	st, code, err = f.hub.PVPushItem(f.ctx, f.user.ID, f.node.ID, id)
	if err != nil || st != "failed" || code != "vaultd_unavailable" {
		t.Fatalf("no cap: %q %q %v", st, code, err)
	}
	noPV(t, ws, 200*time.Millisecond)
	// Another user's node is unknown.
	if _, _, err := f.hub.PVPushItem(f.ctx, "someone-else", f.node.ID, id); err == nil {
		t.Fatal("pushed through another user's node")
	}
}

func TestPVDeleteAndRosterPush(t *testing.T) {
	f := newPVFix(t)
	f.setupVault(rosterJSON(f.node.ID), 10)
	ws := f.connect(t)
	waitFor(t, "online", func() bool { return f.hub.IsOnline(f.node.ID) })
	f.hub.PVPushDelete(f.ctx, f.user.ID, f.node.ID, "item", 7)
	fr := nextPV(t, ws)
	var dd wire.PVDeleteData
	_ = json.Unmarshal(fr.Data, &dd)
	if fr.Type != wire.FramePVDelete || dd.ItemID != "item" || dd.Version != 7 {
		t.Fatalf("%s %+v", fr.Type, dd)
	}
	f.hub.PVPushRoster(f.ctx, f.user.ID, []string{f.node.ID})
	if fr := nextPV(t, ws); fr.Type != wire.FramePVRoster {
		t.Fatal(fr.Type)
	}
	if fr := nextPV(t, ws); fr.Type != wire.FramePVInboxPub {
		t.Fatal(fr.Type)
	}
}

func TestPVRecoverResultUpdatesOnlyOwnRecovery(t *testing.T) {
	f := newPVFix(t)
	f.setupVault("", 0)
	other, err := f.st.CreateNode(f.ctx, contracts.Node{UserID: f.user.ID, Name: "o", Status: contracts.NodeStatusOffline, PubKey: "pk2"})
	if err != nil {
		t.Fatal(err)
	}
	mine, theirs := rid(), rid()
	for id, node := range map[string]string{mine: f.node.ID, theirs: other.ID} {
		if err := f.pv.PVCreateRecovery(f.ctx, f.user.ID, contracts.PVRecovery{ID: id, NodeID: node, Status: "pending", SealedRequest: "r", AttemptsLeft: 5, ReadyAt: 99, CreatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	ws := f.connect(t)
	three := 3
	pvSend(t, ws, "r1", wire.FramePVRecoverResult, wire.PVRecoverResult{RecoveryID: theirs, Status: "ready", SealedUVK: b32bytes()})
	pvSend(t, ws, "r2", wire.FramePVRecoverResult, wire.PVRecoverResult{RecoveryID: mine, Status: "pending", AttemptsLeft: &three, ReadyAt: 555})
	waitFor(t, "update", func() bool { r, _ := f.pv.PVGetRecovery(f.ctx, f.user.ID, mine); return r.AttemptsLeft == 3 })
	if r, _ := f.pv.PVGetRecovery(f.ctx, f.user.ID, mine); r.ReadyAt != 555 || r.Status != "pending" {
		t.Fatalf("%+v", r)
	}
	if r, _ := f.pv.PVGetRecovery(f.ctx, f.user.ID, theirs); r.Status != "pending" || r.SealedUVK != "" {
		t.Fatalf("another node's recovery was changed: %+v", r)
	}
	sealed := b32bytes()
	pvSend(t, ws, "r3", wire.FramePVRecoverResult, wire.PVRecoverResult{RecoveryID: mine, Status: "ready", SealedUVK: sealed})
	waitFor(t, "ready", func() bool {
		r, _ := f.pv.PVGetRecovery(f.ctx, f.user.ID, mine)
		return r.Status == "ready" && r.SealedUVK == sealed
	})
	// A cancelled recovery never comes back.
	if err := f.pv.PVUpdateRecovery(f.ctx, f.user.ID, mine, "cancelled", "", -1, 0, 5); err != nil {
		t.Fatal(err)
	}
	pvSend(t, ws, "r4", wire.FramePVRecoverResult, wire.PVRecoverResult{RecoveryID: mine, Status: "ready", SealedUVK: b32bytes()})
	time.Sleep(200 * time.Millisecond)
	if r, _ := f.pv.PVGetRecovery(f.ctx, f.user.ID, mine); r.Status != "cancelled" {
		t.Fatalf("cancelled recovery resurrected: %+v", r)
	}
}

// serveAs serves a link connection for another node of the same user.
func (f *pvFix) serveAs(t *testing.T, node contracts.Node) *httptest.Server {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = f.hub.ServeNode(w, r, node)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestPVSessionSyncFansOutOnlyWithinRoster(t *testing.T) {
	f := newPVFix(t)
	mk := func(name string) contracts.Node {
		n, err := f.st.CreateNode(f.ctx, contracts.Node{UserID: f.user.ID, Name: name, Status: contracts.NodeStatusOffline, PubKey: "pk" + name})
		if err != nil {
			t.Fatal(err)
		}
		caps := []string{wire.CapPVault}
		_, _ = f.st.UpdateNode(f.ctx, f.user.ID, n.ID, contracts.NodePatch{Caps: &caps})
		return n
	}
	b, c := mk("b"), mk("c")
	f.setupVault(rosterJSON(f.node.ID, b.ID), 10) // c is NOT in the roster
	curT = t
	wsA := f.connect(t)
	wsB := dial(t, f.serveAs(t, b))
	defer wsB.CloseNow()
	wsC := dial(t, f.serveAs(t, c))
	defer wsC.CloseNow()
	waitFor(t, "all online", func() bool { return f.hub.IsOnline(b.ID) && f.hub.IsOnline(c.ID) && f.hub.IsOnline(f.node.ID) })

	sealed := b32bytes()
	pvSend(t, wsA, "ss", wire.FramePVSessionSync, map[string]any{
		"origin_blind": "OB", "captured_at": 123,
		"to": []map[string]string{{"node_id": b.ID, "sealed": sealed}, {"node_id": c.ID, "sealed": sealed}, {"node_id": f.node.ID, "sealed": sealed}},
	})
	fr := nextPV(t, wsB)
	var out wire.PVSessionSyncOut
	_ = json.Unmarshal(fr.Data, &out)
	if fr.Type != wire.FramePVSessionSync || out.FromNode != f.node.ID || out.OriginBlind != "OB" || out.CapturedAt != 123 || out.Sealed != sealed {
		t.Fatalf("%s %+v", fr.Type, out)
	}
	// A sender outside the roster is ignored entirely.
	pvSend(t, wsC, "ss2", wire.FramePVSessionSync, map[string]any{
		"origin_blind": "OB2", "captured_at": 1, "to": []map[string]string{{"node_id": b.ID, "sealed": sealed}},
	})
	noPV(t, wsC, 300*time.Millisecond) // c was not in the roster: nothing sent to it
	noPV(t, wsA, 100*time.Millisecond) // never echoed back to the sender
	noPV(t, wsB, 100*time.Millisecond) // c's sync was dropped
}

func TestPVPeerStoresDeliversAndAcks(t *testing.T) {
	f := newPVFix(t)
	mk := func(name string) contracts.Node {
		n, err := f.st.CreateNode(f.ctx, contracts.Node{UserID: f.user.ID, Name: name, Status: contracts.NodeStatusOffline, PubKey: "pk" + name})
		if err != nil {
			t.Fatal(err)
		}
		caps := []string{wire.CapPVault}
		_, _ = f.st.UpdateNode(f.ctx, f.user.ID, n.ID, contracts.NodePatch{Caps: &caps})
		return n
	}
	b, c := mk("b"), mk("c")
	f.setupVault(rosterJSON(f.node.ID, b.ID), 10) // c is not in the roster
	wsA := f.connect(t)
	sealed := b32bytes()

	// B is offline: the row is stored and nothing is lost.
	id1 := rid()
	pvSend(t, wsA, "p1", wire.FramePVPeer, wire.PVPeerIn{ID: id1, ToNode: b.ID, Sealed: sealed})
	waitFor(t, "peer row", func() bool { r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10); return len(r) == 1 })
	// Not stored: self, node outside the roster, unknown node, bad id, bad sealed.
	pvSend(t, wsA, "p2", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: f.node.ID, Sealed: sealed})
	pvSend(t, wsA, "p3", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: c.ID, Sealed: sealed})
	pvSend(t, wsA, "p4", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: "n_nope", Sealed: sealed})
	pvSend(t, wsA, "p5", wire.FramePVPeer, wire.PVPeerIn{ID: "short", ToNode: b.ID, Sealed: sealed})
	pvSend(t, wsA, "p6", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: b.ID, Sealed: "not+base64=="})
	time.Sleep(200 * time.Millisecond)
	if r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10); len(r) != 1 {
		t.Fatalf("rows %+v", r)
	}
	if r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, c.ID, 10); len(r) != 0 {
		t.Fatalf("c rows %+v", r)
	}

	// B connects and reports its state: the queued delivery arrives; no ack keeps the row.
	wsB := dial(t, f.serveAs(t, b))
	defer wsB.CloseNow()
	waitFor(t, "b online", func() bool { return f.hub.IsOnline(b.ID) })
	pvSend(t, wsB, "s", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 10})
	fr := nextPV(t, wsB)
	var out wire.PVPeerOut
	_ = json.Unmarshal(fr.Data, &out)
	if fr.Type != wire.FramePVPeer || out.ID != id1 || out.FromNode != f.node.ID || out.Sealed != sealed || out.CreatedAt == 0 {
		t.Fatalf("%s %+v", fr.Type, out)
	}
	// A refusal that may pass (roster not accepted yet) keeps the row.
	ack(t, wsB, fr, false, "roster_required", "x")
	time.Sleep(200 * time.Millisecond)
	if r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10); len(r) != 1 {
		t.Fatalf("row dropped on a retryable refusal: %+v", r)
	}
	// A live delivery while B is online is pushed straight away; an ok ack deletes the row.
	id2 := rid()
	pvSend(t, wsA, "p7", wire.FramePVPeer, wire.PVPeerIn{ID: id2, ToNode: b.ID, Sealed: sealed})
	fr = nextPV(t, wsB)
	_ = json.Unmarshal(fr.Data, &out)
	if fr.Type != wire.FramePVPeer || out.ID != id2 {
		t.Fatalf("%s %+v", fr.Type, out)
	}
	ack(t, wsB, fr, true, "", "")
	waitFor(t, "row deleted after ack", func() bool {
		r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10)
		return len(r) == 1 && r[0].ID == id1
	})
	// A permanent refusal deletes too.
	pvSend(t, wsB, "s2", wire.FramePVState, map[string]any{"items": []any{}, "roster_ts": 10})
	fr = nextPV(t, wsB)
	ack(t, wsB, fr, false, "payload_invalid", "x")
	waitFor(t, "row deleted after permanent refusal", func() bool {
		r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10)
		return len(r) == 0
	})
}

func TestPVPeerRefusedFromNodeOutsideRoster(t *testing.T) {
	f := newPVFix(t)
	b, err := f.st.CreateNode(f.ctx, contracts.Node{UserID: f.user.ID, Name: "b", Status: contracts.NodeStatusOffline, PubKey: "pkb"})
	if err != nil {
		t.Fatal(err)
	}
	f.setupVault(rosterJSON(b.ID), 10) // the sender (f.node) is not listed
	ws := f.connect(t)
	pvSend(t, ws, "p", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: b.ID, Sealed: b32bytes()})
	time.Sleep(250 * time.Millisecond)
	if r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10); len(r) != 0 {
		t.Fatalf("rows %+v", r)
	}
}

func TestPVPeerNeverCrossesUsers(t *testing.T) {
	f := newPVFix(t)
	other, err := f.st.CreateUser(f.ctx, "o@x.io", "O", "h")
	if err != nil {
		t.Fatal(err)
	}
	on, err := f.st.CreateNode(f.ctx, contracts.Node{UserID: other.ID, Name: "o", Status: contracts.NodeStatusOffline, PubKey: "pko"})
	if err != nil {
		t.Fatal(err)
	}
	f.setupVault(rosterJSON(f.node.ID, on.ID), 10) // a (forged) roster naming another user's node
	ws := f.connect(t)
	pvSend(t, ws, "p", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: on.ID, Sealed: b32bytes()})
	time.Sleep(250 * time.Millisecond)
	for _, u := range []string{f.user.ID, other.ID} {
		if r, _ := f.pv.PVPeerList(f.ctx, u, on.ID, 10); len(r) != 0 {
			t.Fatalf("user %s rows %+v", u, r)
		}
	}
}

// A pv.peer box is capped at 64 KiB of ciphertext (what vaultd accepts); the hub must not store bigger ones.
func TestPVPeerSealedSizeCap(t *testing.T) {
	f := newPVFix(t)
	b, err := f.st.CreateNode(f.ctx, contracts.Node{UserID: f.user.ID, Name: "b", Status: contracts.NodeStatusOffline, PubKey: "pkb"})
	if err != nil {
		t.Fatal(err)
	}
	caps := []string{wire.CapPVault}
	_, _ = f.st.UpdateNode(f.ctx, f.user.ID, b.ID, contracts.NodePatch{Caps: &caps})
	f.setupVault(rosterJSON(f.node.ID, b.ID), 10)
	ws := f.connect(t)
	raw := func(n int) string {
		x := make([]byte, n)
		rand.Read(x)
		return b64.EncodeToString(x)
	}
	pvSend(t, ws, "big", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: b.ID, Sealed: raw(contracts.PVMaxPeerBytes + 1)})
	pvSend(t, ws, "big2", wire.FramePVPeer, wire.PVPeerIn{ID: rid(), ToNode: b.ID, Sealed: raw(200 << 10)})
	okID := rid()
	pvSend(t, ws, "ok", wire.FramePVPeer, wire.PVPeerIn{ID: okID, ToNode: b.ID, Sealed: raw(contracts.PVMaxPeerBytes)})
	waitFor(t, "64 KiB row", func() bool { r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10); return len(r) == 1 })
	time.Sleep(200 * time.Millisecond)
	r, _ := f.pv.PVPeerList(f.ctx, f.user.ID, b.ID, 10)
	if len(r) != 1 || r[0].ID != okID {
		t.Fatalf("rows %+v", r)
	}
}
