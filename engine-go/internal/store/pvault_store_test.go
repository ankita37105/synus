package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/httpapi/accountstore"
)

var b64u = base64.RawURLEncoding

func pvID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return b64u.EncodeToString(b)
}

// pv1 builds a real pv1 blob (0x01 || nonce24 || XChaCha20-Poly1305) like the browser does.
func pv1(t *testing.T, plaintext string) []byte {
	t.Helper()
	key := make([]byte, 32)
	rand.Read(key)
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 24)
	rand.Read(nonce)
	return append(append([]byte{1}, nonce...), a.Seal(nil, nonce, []byte(plaintext), []byte("aad"))...)
}

type pvKit struct {
	t   *testing.T
	s   *Store
	st  contracts.PVaultStore
	ctx context.Context
	uid string
	now int64
}

func newPVKit(t *testing.T) *pvKit {
	t.Helper()
	cs, err := New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	s := cs.(*Store)
	ctx := context.Background()
	u, err := cs.CreateUser(ctx, "u@example.com", "U", "hash")
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.PVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return &pvKit{t: t, s: s, st: st, ctx: ctx, uid: u.ID, now: 1_760_000_000}
}

func (k *pvKit) setup() {
	k.t.Helper()
	err := k.st.PVSetupVault(k.ctx, contracts.PVSetup{
		State:   contracts.PVState{UserID: k.uid, SignPub: "sp", InboxPub: "ip", CreatedAt: k.now},
		Device:  contracts.PVDevice{ID: pvID(), Name: "d", PubSPKI: "spki"},
		Keywrap: contracts.PVKeywrap{ID: pvID(), Kind: "passphrase", Params: "{}", WrappedUVK: "w", CreatedAt: k.now},
	})
	if err != nil {
		k.t.Fatal(err)
	}
}

func (k *pvKit) put(id string, expect int64, typ, plaintext string, ik string, sites ...string) contracts.PVItemWriteResult {
	k.t.Helper()
	res, err := k.st.PVWriteItem(k.ctx, k.uid, contracts.PVItemWrite{
		ID: id, Type: typ, ExpectVersion: expect, CT: pv1(k.t, plaintext), WrappedIK: ik, Sites: sites, Now: k.now,
	})
	if err != nil {
		k.t.Fatalf("put %s v%d: %v", id, expect, err)
	}
	return res
}

func TestPVSetupIsOnce(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	err := k.st.PVSetupVault(k.ctx, contracts.PVSetup{
		State:  contracts.PVState{UserID: k.uid, SignPub: "x", InboxPub: "y", CreatedAt: k.now},
		Device: contracts.PVDevice{ID: pvID(), Name: "d", PubSPKI: "s"}, Keywrap: contracts.PVKeywrap{ID: pvID(), Kind: "passphrase", WrappedUVK: "w"},
	})
	if !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("second setup: %v", err)
	}
	st, _ := k.st.PVGetState(k.ctx, k.uid)
	if st.SignPub != "sp" || st.LockState != contracts.PVLockOK {
		t.Fatalf("state %+v", st)
	}
}

func TestPVItemVersionConflicts(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	id := pvID()
	r := k.put(id, 0, "env", "plain", "ik1")
	if r.Item.Version != 1 {
		t.Fatalf("created at version %d", r.Item.Version)
	}
	// Creating again with 0 conflicts and reports the current version.
	_, err := k.st.PVWriteItem(k.ctx, k.uid, contracts.PVItemWrite{ID: id, Type: "env", ExpectVersion: 0, CT: pv1(t, "x"), WrappedIK: "ik1", Now: k.now})
	var vc *contracts.PVVersionConflict
	if !errors.As(err, &vc) || vc.Current != 1 {
		t.Fatalf("create twice: %v", err)
	}
	// A stale writer loses; the right version wins and bumps by exactly one.
	k.put(id, 1, "env", "v2", "ik1")
	_, err = k.st.PVWriteItem(k.ctx, k.uid, contracts.PVItemWrite{ID: id, Type: "env", ExpectVersion: 1, CT: pv1(t, "x"), WrappedIK: "ik1", Now: k.now})
	if !errors.As(err, &vc) || vc.Current != 2 {
		t.Fatalf("stale write: %v", err)
	}
	// Update of a missing item with a non-zero version conflicts at 0.
	_, err = k.st.PVWriteItem(k.ctx, k.uid, contracts.PVItemWrite{ID: pvID(), Type: "env", ExpectVersion: 4, CT: pv1(t, "x"), WrappedIK: "ik", Now: k.now})
	if !errors.As(err, &vc) || vc.Current != 0 {
		t.Fatalf("missing item: %v", err)
	}
	// The type is immutable.
	_, err = k.st.PVWriteItem(k.ctx, k.uid, contracts.PVItemWrite{ID: id, Type: "note", ExpectVersion: 2, CT: pv1(t, "x"), WrappedIK: "ik1", Now: k.now})
	if !errors.Is(err, contracts.ErrConflict) || errors.As(err, &vc) {
		t.Fatalf("type change: %v", err)
	}
}

func TestPVItemCapAndTombstones(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	var first string
	for i := 0; i < contracts.PVMaxItems; i++ {
		id := pvID()
		if i == 0 {
			first = id
		}
		k.put(id, 0, "note", "n", "ik")
	}
	_, err := k.st.PVWriteItem(k.ctx, k.uid, contracts.PVItemWrite{ID: pvID(), Type: "note", CT: pv1(t, "x"), WrappedIK: "ik", Now: k.now})
	if !errors.Is(err, contracts.ErrPVLimit) {
		t.Fatalf("501st item: %v", err)
	}
	// Deleting frees a slot, leaves a tombstone, and a wrong version is refused.
	var vc *contracts.PVVersionConflict
	if _, _, err := k.st.PVDeleteItem(k.ctx, k.uid, first, 9, k.now); !errors.As(err, &vc) {
		t.Fatalf("delete with wrong version: %v", err)
	}
	_, tomb, err := k.st.PVDeleteItem(k.ctx, k.uid, first, 1, k.now+10)
	if err != nil || tomb != 2 {
		t.Fatalf("delete: %d %v", tomb, err)
	}
	k.put(pvID(), 0, "note", "n", "ik")
	live, _ := k.st.PVListItems(k.ctx, k.uid, "", 0)
	if len(live) != contracts.PVMaxItems {
		t.Fatalf("live = %d", len(live))
	}
	for _, it := range live {
		if it.Deleted {
			t.Fatal("tombstone in the plain list")
		}
	}
	since, _ := k.st.PVListItems(k.ctx, k.uid, "", k.now+5)
	var tombs int
	for _, it := range since {
		if it.Deleted {
			tombs++
			if len(it.CT) != 0 || it.Version != 2 {
				t.Fatalf("tombstone %+v", it)
			}
		}
	}
	if tombs != 1 {
		t.Fatalf("tombstones since = %d", tombs)
	}
	// Deleting again is idempotent; cleanup keeps young tombstones, drops old ones.
	if _, _, err := k.st.PVDeleteItem(k.ctx, k.uid, first, 2, k.now+11); err != nil {
		t.Fatal(err)
	}
	_ = k.st.PVCleanup(k.ctx, k.now+86400)
	if it, err := k.st.PVGetItem(k.ctx, k.uid, first); err != nil || !it.Deleted {
		t.Fatalf("young tombstone gone: %v", err)
	}
	_ = k.st.PVCleanup(k.ctx, k.now+31*86400)
	if _, err := k.st.PVGetItem(k.ctx, k.uid, first); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("old tombstone kept: %v", err)
	}
}

func TestPVItemSitesAndTypeFilter(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	a, b := pvID(), pvID()
	s1, s2 := "site1", "site2"
	k.put(a, 0, "login", "x", "ik", s1, s2, s1)
	k.put(b, 0, "env", "y", "ik")
	got, err := k.st.PVGetItem(k.ctx, k.uid, a)
	if err != nil || len(got.Sites) != 2 {
		t.Fatalf("sites %v %v", got.Sites, err)
	}
	logins, _ := k.st.PVListItems(k.ctx, k.uid, "login", 0)
	if len(logins) != 1 || logins[0].ID != a || len(logins[0].Sites) != 2 {
		t.Fatalf("login list %+v", logins)
	}
	k.put(a, 1, "login", "x2", "ik", s2)
	if got, _ := k.st.PVGetItem(k.ctx, k.uid, a); len(got.Sites) != 1 || got.Sites[0] != s2 {
		t.Fatalf("sites after update %v", got.Sites)
	}
}

func (k *pvKit) node(name string) string {
	k.t.Helper()
	n, err := k.s.CreateNode(k.ctx, contracts.Node{UserID: k.uid, Name: name, Status: contracts.NodeStatusOffline, PubKey: "pk"})
	if err != nil {
		k.t.Fatal(err)
	}
	return n.ID
}

func TestPVGrantLifecycle(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	n1, n2 := k.node("a"), k.node("b")
	id := pvID()
	k.put(id, 0, "env", "secret", "ik1")
	var vc *contracts.PVVersionConflict
	// A grant must name the item's current version.
	if err := k.st.PVPutGrant(k.ctx, k.uid, contracts.PVGrant{ItemID: id, NodeID: n1, SealedIK: "s"}, 5, k.now); !errors.As(err, &vc) || vc.Current != 1 {
		t.Fatalf("stale grant: %v", err)
	}
	for _, n := range []string{n1, n2} {
		if err := k.st.PVPutGrant(k.ctx, k.uid, contracts.PVGrant{ItemID: id, NodeID: n, SealedIK: "sealed-" + n}, 1, k.now); err != nil {
			t.Fatal(err)
		}
	}
	// Ack: applied only for the item's current version.
	if err := k.st.PVSetGrantState(k.ctx, k.uid, id, n1, "applied", 1, "", k.now); err != nil {
		t.Fatal(err)
	}
	gs, _ := k.st.PVGrantsForNode(k.ctx, k.uid, n1)
	if len(gs) != 1 || gs[0].State != "applied" || gs[0].AppliedVersion != 1 {
		t.Fatalf("grants %+v", gs)
	}
	// Content update with the same item key: every holder is re-queued, nodes returned for the push.
	res := k.put(id, 1, "env", "secret2", "ik1")
	if res.IKChanged || len(res.GrantNodes) != 2 {
		t.Fatalf("update result %+v", res)
	}
	gs, _ = k.st.PVGrantsForNode(k.ctx, k.uid, n1)
	if gs[0].State != "queued" || gs[0].Error != "" {
		t.Fatalf("after content update: %+v", gs[0])
	}
	// A late ack for version 1 must not mark the grant applied at version 2.
	if err := k.st.PVSetGrantState(k.ctx, k.uid, id, n1, "applied", 1, "", k.now); err != nil {
		t.Fatal(err)
	}
	gs, _ = k.st.PVGrantsForNode(k.ctx, k.uid, n1)
	if gs[0].State != "queued" {
		t.Fatalf("stale ack marked it %s", gs[0].State)
	}
	// Key rotation: the stored sealed_ik is stale until the browser re-grants.
	res = k.put(id, 2, "env", "secret3", "ik2")
	if !res.IKChanged {
		t.Fatal("IK change not detected")
	}
	gs, _ = k.st.PVGrantsForNode(k.ctx, k.uid, n2)
	if gs[0].Error != contracts.PVGrantRekeyPending {
		t.Fatalf("grant after rotation: %+v", gs[0])
	}
	if err := k.st.PVPutGrant(k.ctx, k.uid, contracts.PVGrant{ItemID: id, NodeID: n2, SealedIK: "new"}, 3, k.now); err != nil {
		t.Fatal(err)
	}
	gs, _ = k.st.PVGrantsForNode(k.ctx, k.uid, n2)
	if gs[0].Error != "" || gs[0].SealedIK != "new" || gs[0].State != "queued" {
		t.Fatalf("after re-grant: %+v", gs[0])
	}
	// Deleting one grant leaves the other; deleting the item drops the rest and reports the nodes.
	if err := k.st.PVDeleteGrant(k.ctx, k.uid, id, n1); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVDeleteGrant(k.ctx, k.uid, id, n1); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	nodes, _, err := k.st.PVDeleteItem(k.ctx, k.uid, id, 3, k.now)
	if err != nil || len(nodes) != 1 || nodes[0] != n2 {
		t.Fatalf("delete item nodes %v %v", nodes, err)
	}
	if all, _ := k.st.PVListGrants(k.ctx, k.uid); len(all) != 0 {
		t.Fatalf("grants survived item delete: %+v", all)
	}
}

func TestPVKeywrapRules(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	wraps, _ := k.st.PVListKeywraps(k.ctx, k.uid)
	if len(wraps) != 1 {
		t.Fatal("setup wrap missing")
	}
	only := wraps[0].ID
	if err := k.st.PVDeleteKeywrap(k.ctx, k.uid, only); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("deleting the last wrap: %v", err)
	}
	r1 := pvID()
	if err := k.st.PVPutKeywrap(k.ctx, k.uid, contracts.PVKeywrap{ID: r1, Kind: "recovery", WrappedUVK: "a", CreatedAt: k.now}); err != nil {
		t.Fatal(err)
	}
	// A new recovery wrap replaces the old one.
	r2 := pvID()
	if err := k.st.PVPutKeywrap(k.ctx, k.uid, contracts.PVKeywrap{ID: r2, Kind: "recovery", WrappedUVK: "b", CreatedAt: k.now}); err != nil {
		t.Fatal(err)
	}
	wraps, _ = k.st.PVListKeywraps(k.ctx, k.uid)
	var rec int
	for _, w := range wraps {
		if w.Kind == "recovery" {
			rec++
			if w.ID != r2 {
				t.Fatal("old recovery wrap kept")
			}
		}
	}
	if rec != 1 {
		t.Fatalf("recovery wraps = %d", rec)
	}
	// Node wraps do not count toward the last-wrap rule and are capped at 2.
	for i := 0; i < 2; i++ {
		if err := k.st.PVPutKeywrap(k.ctx, k.uid, contracts.PVKeywrap{ID: pvID(), Kind: "node", WrappedUVK: "n", CreatedAt: k.now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.st.PVPutKeywrap(k.ctx, k.uid, contracts.PVKeywrap{ID: pvID(), Kind: "node", WrappedUVK: "n", CreatedAt: k.now}); !errors.Is(err, contracts.ErrPVLimit) {
		t.Fatalf("third node wrap: %v", err)
	}
	if err := k.st.PVDeleteKeywrap(k.ctx, k.uid, only); err != nil {
		t.Fatalf("passphrase wrap removable while a recovery wrap exists: %v", err)
	}
	if err := k.st.PVDeleteKeywrap(k.ctx, k.uid, r2); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("recovery wrap is now the last: %v", err)
	}
}

func TestPVDeviceLimitAndRevoke(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	for i := 0; i < contracts.PVMaxDevices-1; i++ { // setup added one
		if err := k.st.PVAddDevice(k.ctx, k.uid, contracts.PVDevice{ID: pvID(), Name: "d", PubSPKI: "s", CreatedAt: k.now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.st.PVAddDevice(k.ctx, k.uid, contracts.PVDevice{ID: pvID(), Name: "d", PubSPKI: "s"}); !errors.Is(err, contracts.ErrPVLimit) {
		t.Fatalf("11th device: %v", err)
	}
	devs, _ := k.st.PVListDevices(k.ctx, k.uid)
	if err := k.st.PVRevokeDevice(k.ctx, k.uid, devs[0].ID, k.now); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVRevokeDevice(k.ctx, k.uid, devs[0].ID, k.now); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("double revoke: %v", err)
	}
	if err := k.st.PVAddDevice(k.ctx, k.uid, contracts.PVDevice{ID: pvID(), Name: "d", PubSPKI: "s"}); err != nil {
		t.Fatalf("revoked devices must free a slot: %v", err)
	}
	d, _ := k.st.PVGetDevice(k.ctx, k.uid, devs[0].ID)
	if d.RevokedAt != k.now {
		t.Fatalf("revoked_at %d", d.RevokedAt)
	}
}

func TestPVRosterOnlyMovesForward(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	if err := k.st.PVSetRoster(k.ctx, k.uid, "r1", "s1", 10, k.now); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []int64{10, 9} {
		if err := k.st.PVSetRoster(k.ctx, k.uid, "rX", "sX", ts, k.now); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("ts %d: %v", ts, err)
		}
	}
	if err := k.st.PVSetRoster(k.ctx, k.uid, "r2", "s2", 11, k.now); err != nil {
		t.Fatal(err)
	}
	st, _ := k.st.PVGetState(k.ctx, k.uid)
	if st.Roster != "r2" || st.RosterTS != 11 {
		t.Fatalf("%+v", st)
	}
}

func TestPVInboxIdempotentAndCapped(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	n := k.node("a")
	id := pvID()
	for i := 0; i < 3; i++ {
		if err := k.st.PVInboxPut(k.ctx, k.uid, contracts.PVInboxItem{ID: id, NodeID: n, Sealed: "s", CreatedAt: k.now}); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := k.st.PVInboxList(k.ctx, k.uid)
	if len(rows) != 1 {
		t.Fatalf("idempotent upsert made %d rows", len(rows))
	}
	for i := 1; i < contracts.PVMaxInbox; i++ {
		if err := k.st.PVInboxPut(k.ctx, k.uid, contracts.PVInboxItem{ID: pvID(), NodeID: n, Sealed: "s", CreatedAt: k.now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.st.PVInboxPut(k.ctx, k.uid, contracts.PVInboxItem{ID: pvID(), NodeID: n, Sealed: "s"}); !errors.Is(err, contracts.ErrPVLimit) {
		t.Fatalf("over the cap: %v", err)
	}
	if err := k.st.PVInboxPut(k.ctx, k.uid, contracts.PVInboxItem{ID: pvID(), NodeID: n, Sealed: strings.Repeat("x", contracts.PVMaxInboxBytes+1)}); !errors.Is(err, contracts.ErrPVLimit) {
		t.Fatalf("oversize row: %v", err)
	}
	if err := k.st.PVInboxDelete(k.ctx, k.uid, id); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVInboxDelete(k.ctx, k.uid, id); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestPVHandshakeSingleUseIsAtomic(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	h := contracts.PVHandshake{ID: pvID(), UserID: k.uid, SessionID: "s", DeviceID: "d", Challenge: "c", Origin: "o", CreatedAt: k.now, ExpiresAt: k.now + 30}
	if err := k.st.PVCreateHandshake(k.ctx, h); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVUseHandshake(k.ctx, k.uid, h.ID, k.now, "sig"); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVUseHandshake(k.ctx, k.uid, h.ID, k.now+1, "sig2"); !errors.Is(err, contracts.ErrPVHandshakeUsed) {
		t.Fatalf("second use: %v", err)
	}
	got, _ := k.st.PVGetHandshake(k.ctx, k.uid, h.ID)
	if !got.Used || got.SigHash != "sig" || got.UsedAt != k.now {
		t.Fatalf("%+v", got)
	}
	if _, err := k.st.PVGetHandshake(k.ctx, "other", h.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatal("handshake visible to another user")
	}
	// Cleanup drops handshakes older than an hour.
	_ = k.st.PVCleanup(k.ctx, k.now+7200)
	if _, err := k.st.PVGetHandshake(k.ctx, k.uid, h.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatal("old handshake kept")
	}
}

func TestPVLockDeletesOpenRows(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	sid := pvID() + pvID()
	if err := k.s.CreateSession(k.ctx, accountstore.Session{ID: sid, UserID: k.uid, CreatedAt: time.Now(), LastSeen: time.Now()}, 10, timeZero()); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVSetOpen(k.ctx, contracts.PVOpen{SessionID: sid, UserID: k.uid, Scope: "open", OpenUntil: k.now + 600}); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVLockVault(k.ctx, k.uid, "replay", k.now); err != nil {
		t.Fatal(err)
	}
	if _, err := k.st.PVGetOpen(k.ctx, sid); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatal("open row survived the lock")
	}
	st, _ := k.st.PVGetState(k.ctx, k.uid)
	if st.LockState != "reverify" || st.LockReason != "replay" || st.LockedAt != k.now {
		t.Fatalf("%+v", st)
	}
	if err := k.st.PVUnlockVault(k.ctx, k.uid, k.now); err != nil {
		t.Fatal(err)
	}
	if st, _ := k.st.PVGetState(k.ctx, k.uid); st.LockState != "ok" {
		t.Fatal("still locked")
	}
}

func TestPVRecoveryBookkeeping(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	n := k.node("a")
	r := contracts.PVRecovery{ID: pvID(), NodeID: n, Status: "pending", SealedRequest: "sr", AttemptsLeft: 5, ReadyAt: k.now + 86400, CreatedAt: k.now}
	if err := k.st.PVCreateRecovery(k.ctx, k.uid, r); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVUpdateRecovery(k.ctx, k.uid, r.ID, "pending", "", 3, 0, k.now); err != nil {
		t.Fatal(err)
	}
	if err := k.st.PVUpdateRecovery(k.ctx, k.uid, r.ID, "ready", "sealed-uvk", -1, 0, k.now); err != nil {
		t.Fatal(err)
	}
	got, err := k.st.PVLatestRecovery(k.ctx, k.uid)
	if err != nil || got.Status != "ready" || got.SealedUVK != "sealed-uvk" || got.AttemptsLeft != 3 || got.ReadyAt != r.ReadyAt {
		t.Fatalf("%+v %v", got, err)
	}
	if err := k.st.PVUpdateRecovery(k.ctx, k.uid, r.ID, "cancelled", "", -1, 0, k.now+5); err != nil {
		t.Fatal(err)
	}
	if got, _ := k.st.PVGetRecovery(k.ctx, k.uid, r.ID); got.Status != "cancelled" || got.ResolvedAt != k.now+5 {
		t.Fatalf("%+v", got)
	}
}

// markers are plaintexts that must never reach a pv_* or account_* row.
var markers = []string{
	"hunter2-MARKER-password", "sk-live-MARKER-apikey", "alice@bank.example-MARKER", "JBSWY3DPEHPK3PXP-MARKER", "MARKER-note-body",
}

// TestPVNoPlaintextInAnyRow stores items whose (client-side encrypted) payloads
// contain known plaintext markers, then scans every column of every pv_* and
// account_* table for them. Only ciphertext may be there.
func TestPVNoPlaintextInAnyRow(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	n := k.node("a")
	for i, m := range markers {
		id := pvID()
		k.put(id, 0, []string{"env", "login", "note", "session", "connector_dek"}[i%5],
			fmt.Sprintf(`{"v":1,"label":"x","value":%q}`, m), b64u.EncodeToString(append([]byte{1}, make([]byte, 72)...)))
		if err := k.st.PVPutGrant(k.ctx, k.uid, contracts.PVGrant{ItemID: id, NodeID: n, SealedIK: b64u.EncodeToString(make([]byte, 80))}, 1, k.now); err != nil {
			t.Fatal(err)
		}
	}
	// The detector works: a deliberately planted marker is found.
	if hits := k.scanForMarkers(t); len(hits) != 0 {
		t.Fatalf("plaintext marker found in stored rows: %v", hits)
	}
	if _, err := k.s.control.Exec(`INSERT INTO pv_inbox(user_id,id,node_id,sealed,created_at) VALUES(?,?,?,?,1)`, k.uid, pvID(), n, markers[0]); err != nil {
		t.Fatal(err)
	}
	if hits := k.scanForMarkers(t); len(hits) == 0 {
		t.Fatal("scanner did not detect a planted marker; the test proves nothing")
	}
}

func (k *pvKit) scanForMarkers(t *testing.T) []string {
	t.Helper()
	rows, err := k.s.control.Query(`SELECT name FROM sqlite_master WHERE type='table' AND (name LIKE 'pv\_%' ESCAPE '\' OR name LIKE 'account\_%' ESCAPE '\')`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	var hits []string
	for _, tb := range tables {
		rs, err := k.s.control.Query("SELECT * FROM " + tb)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rs.Columns()
		for rs.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rs.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				var raw []byte
				switch x := v.(type) {
				case []byte:
					raw = x
				case string:
					raw = []byte(x)
				default:
					continue
				}
				for _, m := range markers {
					if bytes.Contains(raw, []byte(m)) || bytes.Contains([]byte(b64u.EncodeToString(raw)), []byte(m)) {
						hits = append(hits, tb+"."+cols[i])
					}
				}
			}
		}
		rs.Close()
	}
	return hits
}

func TestPVDeleteAccountPurgesEveryTable(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	n := k.node("a")
	ctx := k.ctx
	id := pvID()
	k.put(id, 0, "env", "x", "ik", "site")
	_ = k.st.PVPutGrant(ctx, k.uid, contracts.PVGrant{ItemID: id, NodeID: n, SealedIK: "s"}, 1, k.now)
	_ = k.st.PVUpsertNodeKey(ctx, k.uid, contracts.PVNodeKey{NodeID: n, VaultPub: "p", FP: "f", UpdatedAt: k.now})
	_ = k.st.PVInboxPut(ctx, k.uid, contracts.PVInboxItem{ID: pvID(), NodeID: n, Sealed: "s", CreatedAt: k.now})
	_ = k.st.PVCreateHandshake(ctx, contracts.PVHandshake{ID: pvID(), UserID: k.uid, SessionID: "s", DeviceID: "d", Challenge: "c", Origin: "o", CreatedAt: k.now, ExpiresAt: k.now + 30})
	_ = k.st.PVCreateRecovery(ctx, k.uid, contracts.PVRecovery{ID: pvID(), NodeID: n, Status: "pending", SealedRequest: "r", AttemptsLeft: 5, ReadyAt: k.now, CreatedAt: k.now})
	as, err := k.s.AccountSec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = as.ASSetPendingEmail(ctx, k.uid, "a@b.c", k.now)
	_ = as.ASCreateOTP(ctx, contracts.AccountOTP{ID: pvID(), UserID: k.uid, Purpose: "reverify", CodeHash: "h", ExpiresAt: k.now + 600, CreatedAt: k.now})
	_ = as.ASPutTOTP(ctx, k.uid, []byte("enc"), k.now)
	_ = as.ASReplaceBackupCodes(ctx, k.uid, []string{"h1", "h2"})
	_ = as.ASAddPasskey(ctx, k.uid, contracts.AccountPasskey{ID: "cred", Name: "k", PublicKey: []byte("pk"), CreatedAt: k.now})
	_ = as.ASPutChallenge(ctx, contracts.AccountChallenge{ID: pvID(), UserID: k.uid, Kind: "passkey_register", Data: "d", ExpiresAt: k.now + 300})

	if err := k.s.DeleteUserData(ctx, k.uid); err != nil {
		t.Fatalf("delete user data: %v", err)
	}
	for _, tb := range []string{"pv_state", "pv_keywraps", "pv_devices", "pv_items", "pv_sites", "pv_node_grants", "pv_node_keys", "pv_inbox",
		"pv_session_open", "pv_handshakes", "pv_recoveries", "account_email", "account_otps", "account_totp", "account_backup_codes", "account_passkeys", "account_challenges"} {
		var c int
		if err := k.s.control.QueryRow("SELECT COUNT(*) FROM " + tb).Scan(&c); err != nil {
			t.Fatalf("%s: %v", tb, err)
		}
		if c != 0 {
			t.Errorf("%s still has %d row(s) after the account was deleted", tb, c)
		}
	}
}

func TestAccountSecStoreBasics(t *testing.T) {
	k := newPVKit(t)
	ctx := k.ctx
	as, _ := k.s.AccountSec(ctx)
	if e, err := as.ASGetEmail(ctx, k.uid); err != nil || e.Email != "" || e.VerifiedAt != 0 {
		t.Fatalf("empty email %+v %v", e, err)
	}
	// Challenges are single use and expire.
	c := contracts.AccountChallenge{ID: "c1", UserID: k.uid, Kind: "passkey_register", Data: "d", ExpiresAt: k.now + 300}
	_ = as.ASPutChallenge(ctx, c)
	if _, err := as.ASTakeChallenge(ctx, k.uid, "c1", "passkey_assert", k.now); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("wrong kind: %v", err)
	}
	if _, err := as.ASTakeChallenge(ctx, k.uid, "c1", "passkey_register", k.now+301); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := as.ASTakeChallenge(ctx, k.uid, "c1", "passkey_register", k.now); err != nil {
		t.Fatal(err)
	}
	if _, err := as.ASTakeChallenge(ctx, k.uid, "c1", "passkey_register", k.now); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second take: %v", err)
	}
	// TOTP step can only advance.
	_ = as.ASPutTOTP(ctx, k.uid, []byte("enc"), k.now)
	if err := as.ASConfirmTOTP(ctx, k.uid, 100, k.now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		step int64
		want bool
	}{{100, false}, {99, false}, {101, true}, {101, false}} {
		if got, _ := as.ASAdvanceTOTPStep(ctx, k.uid, c.step); got != c.want {
			t.Errorf("advance to %d = %v, want %v", c.step, got, c.want)
		}
	}
	if err := as.ASPutTOTP(ctx, k.uid, []byte("other"), k.now); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("replacing a confirmed secret: %v", err)
	}
}

func timeZero() time.Time { return time.Now().Add(-24 * time.Hour) }
