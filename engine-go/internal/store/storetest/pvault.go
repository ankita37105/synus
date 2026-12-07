package storetest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/httpapi/accountstore"
)

// RunPVault runs the Private Vault and account-security conformance suite
// (contracts.PVaultStore, contracts.AccountSecStore, delete-account purge)
// against st, which must implement PVaultProvider, AccountSecProvider and
// accountstore.Store. SQLite and Postgres are held to the same behaviour.
func RunPVault(t *testing.T, st contracts.Store) {
	ctx := context.Background()
	pp, ok := st.(contracts.PVaultProvider)
	if !ok {
		t.Fatal("store has no PVaultProvider")
	}
	pv, err := pp.PVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	as, err := st.(contracts.AccountSecProvider).AccountSec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acct := st.(accountstore.Store)
	now := time.Now().Unix()
	id := func() string {
		b := make([]byte, 16)
		rand.Read(b)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	user := func(t *testing.T) string {
		t.Helper()
		u, err := st.CreateUser(ctx, fmt.Sprintf("pv-%s@example.com", id()), "N", "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	node := func(t *testing.T, uid string) string {
		t.Helper()
		n, err := st.CreateNode(ctx, contracts.Node{UserID: uid, Name: "n", Status: contracts.NodeStatusOffline, PubKey: "pk-" + id()})
		if err != nil {
			t.Fatal(err)
		}
		return n.ID
	}
	setup := func(t *testing.T, uid string) {
		t.Helper()
		if err := pv.PVSetupVault(ctx, contracts.PVSetup{
			State:   contracts.PVState{UserID: uid, SignPub: "sp", InboxPub: "ip", CreatedAt: now},
			Device:  contracts.PVDevice{ID: id(), Name: "d", PubSPKI: "spki"},
			Keywrap: contracts.PVKeywrap{ID: id(), Kind: "passphrase", Params: "{}", WrappedUVK: "w", CreatedAt: now},
		}); err != nil {
			t.Fatal(err)
		}
	}
	put := func(t *testing.T, uid, iid string, expect int64, ik string, sites ...string) contracts.PVItemWriteResult {
		t.Helper()
		r, err := pv.PVWriteItem(ctx, uid, contracts.PVItemWrite{ID: iid, Type: "env", ExpectVersion: expect, CT: []byte{1, 2, 3}, WrappedIK: ik, Sites: sites, Now: now})
		if err != nil {
			t.Fatalf("write item: %v", err)
		}
		return r
	}

	t.Run("SessionHealthSitesRefresh", func(t *testing.T) {
		ss, ok := pv.(contracts.PVSessionStore)
		if !ok {
			t.Fatal("store has no PVSessionStore")
		}
		uid, other := user(t), user(t)
		n1, n2 := node(t, uid), node(t, uid)
		rows := func(n string, sites ...string) []contracts.PVSessionHealth {
			var out []contracts.PVSessionHealth
			for i, s := range sites {
				out = append(out, contracts.PVSessionHealth{NodeID: n, BlindSite: s, Status: []string{"fresh", "expiring", "expired"}[i%3], CapturedAt: now - int64(i)})
			}
			return out
		}
		if err := ss.PVReplaceSessionHealth(ctx, uid, n1, rows(n1, "s_a", "s_b"), now); err != nil {
			t.Fatal(err)
		}
		if err := ss.PVReplaceSessionHealth(ctx, uid, n2, rows(n2, "s_a"), now); err != nil {
			t.Fatal(err)
		}
		got, err := ss.PVListSessionHealth(ctx, uid)
		if err != nil || len(got) != 3 || got[0].BlindSite != "s_a" || got[0].UpdatedAt != now {
			t.Fatalf("%+v %v", got, err)
		}
		// Replace is per node: n1 loses s_b, n2 is untouched.
		if err := ss.PVReplaceSessionHealth(ctx, uid, n1, rows(n1, "s_a"), now+5); err != nil {
			t.Fatal(err)
		}
		if got, _ = ss.PVListSessionHealth(ctx, uid); len(got) != 2 {
			t.Fatalf("%+v", got)
		}
		if got, _ = ss.PVListSessionHealth(ctx, other); len(got) != 0 {
			t.Fatalf("another user sees rows: %+v", got)
		}
		if err := ss.PVDeleteSessionHealth(ctx, uid, "s_a"); err != nil {
			t.Fatal(err)
		}
		if got, _ = ss.PVListSessionHealth(ctx, uid); len(got) != 0 {
			t.Fatalf("%+v", got)
		}

		// Site policy: upsert, list, delete by setting single_session=false.
		if err := ss.PVPutSite(ctx, uid, contracts.PVSite{BlindSite: "s_a", SingleSession: true, OwnerNode: n1}, now); err != nil {
			t.Fatal(err)
		}
		if err := ss.PVPutSite(ctx, uid, contracts.PVSite{BlindSite: "s_a", SingleSession: true, OwnerNode: n2}, now+1); err != nil {
			t.Fatal(err)
		}
		sites, err := ss.PVListSites(ctx, uid)
		if err != nil || len(sites) != 1 || sites[0].OwnerNode != n2 || !sites[0].SingleSession {
			t.Fatalf("%+v %v", sites, err)
		}
		if sites, _ = ss.PVListSites(ctx, other); len(sites) != 0 {
			t.Fatal("another user sees a site rule")
		}
		if err := ss.PVPutSite(ctx, uid, contracts.PVSite{BlindSite: "s_a"}, now+2); err != nil {
			t.Fatal(err)
		}
		if sites, _ = ss.PVListSites(ctx, uid); len(sites) != 0 {
			t.Fatalf("%+v", sites)
		}

		// Refresh: one attempt per site per gap, atomic.
		ok1, _, err := ss.PVBeginRefresh(ctx, uid, "s_r", n1, now, contracts.PVRefreshGap)
		if err != nil || !ok1 {
			t.Fatalf("first attempt: %v %v", ok1, err)
		}
		ok2, retry, err := ss.PVBeginRefresh(ctx, uid, "s_r", n1, now+60, contracts.PVRefreshGap)
		if err != nil || ok2 || retry != contracts.PVRefreshGap-60 {
			t.Fatalf("second attempt: %v %d %v", ok2, retry, err)
		}
		if ok3, _, _ := ss.PVBeginRefresh(ctx, other, "s_r", "", now+60, contracts.PVRefreshGap); !ok3 {
			t.Fatal("limit is per user")
		}
		if err := ss.PVFinishRefresh(ctx, uid, "s_r", "task1", contracts.PVRefreshFailed, "boom", now+90); err != nil {
			t.Fatal(err)
		}
		rl, _ := ss.PVListRefresh(ctx, uid)
		if len(rl) != 1 || rl[0].State != "failed" || rl[0].Error != "boom" || rl[0].TaskID != "task1" || rl[0].NodeID != n1 {
			t.Fatalf("%+v", rl)
		}
		if ok4, _, _ := ss.PVBeginRefresh(ctx, uid, "s_r", n2, now+contracts.PVRefreshGap+1, contracts.PVRefreshGap); !ok4 {
			t.Fatal("a new attempt is allowed after the gap")
		}
		rl, _ = ss.PVListRefresh(ctx, uid)
		if rl[0].State != "running" || rl[0].Error != "" || rl[0].NodeID != n2 {
			t.Fatalf("%+v", rl)
		}
	})

	t.Run("StateAndSetup", func(t *testing.T) {
		uid := user(t)
		if _, err := pv.PVGetState(ctx, uid); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("state before setup: %v", err)
		}
		setup(t, uid)
		err := pv.PVSetupVault(ctx, contracts.PVSetup{
			State:  contracts.PVState{UserID: uid, SignPub: "x", InboxPub: "y", CreatedAt: now},
			Device: contracts.PVDevice{ID: id(), Name: "d", PubSPKI: "s"}, Keywrap: contracts.PVKeywrap{ID: id(), Kind: "passphrase", WrappedUVK: "w"},
		})
		if !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("second setup: %v", err)
		}
		s, _ := pv.PVGetState(ctx, uid)
		if s.LockState != "ok" || s.SignPub != "sp" || s.InboxPub != "ip" || s.CreatedAt != now || s.Strict {
			t.Fatalf("%+v", s)
		}
		if err := pv.PVSetStrict(ctx, uid, true, now); err != nil {
			t.Fatal(err)
		}
		if s, _ = pv.PVGetState(ctx, uid); !s.Strict {
			t.Fatal("strict not stored")
		}
		if err := pv.PVLockVault(ctx, uid, "replay", now+5); err != nil {
			t.Fatal(err)
		}
		if s, _ = pv.PVGetState(ctx, uid); s.LockState != "reverify" || s.LockReason != "replay" || s.LockedAt != now+5 {
			t.Fatalf("%+v", s)
		}
		if err := pv.PVUnlockVault(ctx, uid, now+6); err != nil {
			t.Fatal(err)
		}
		if s, _ = pv.PVGetState(ctx, uid); s.LockState != "ok" {
			t.Fatal("not unlocked")
		}
		if err := pv.PVSetRoster(ctx, uid, "r1", "s1", 10, now); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVSetRoster(ctx, uid, "r0", "s0", 10, now); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("roster ts rollback: %v", err)
		}
	})

	t.Run("KeywrapsAndDevices", func(t *testing.T) {
		uid := user(t)
		setup(t, uid)
		wraps, _ := pv.PVListKeywraps(ctx, uid)
		if len(wraps) != 1 {
			t.Fatal("setup wrap missing")
		}
		if err := pv.PVDeleteKeywrap(ctx, uid, wraps[0].ID); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("last wrap deletable: %v", err)
		}
		r1, r2 := id(), id()
		for _, r := range []string{r1, r2} {
			if err := pv.PVPutKeywrap(ctx, uid, contracts.PVKeywrap{ID: r, Kind: "recovery", Params: "{}", WrappedUVK: "x", CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		wraps, _ = pv.PVListKeywraps(ctx, uid)
		if len(wraps) != 2 {
			t.Fatalf("recovery wrap not replaced: %d wraps", len(wraps))
		}
		// The hub wrap (kind "hub"): one per user, a new one replaces the old, and it is never
		// counted as a way to unlock when the last passphrase/passkey/recovery wrap is deleted.
		h1, h2 := id(), id()
		for _, h := range []string{h1, h2} {
			if err := pv.PVPutKeywrap(ctx, uid, contracts.PVKeywrap{ID: h, Kind: "hub", Params: "{}", WrappedUVK: "sealed-" + h, CreatedAt: now}); err != nil {
				t.Fatalf("hub wrap: %v", err)
			}
		}
		wraps, _ = pv.PVListKeywraps(ctx, uid)
		hubs := 0
		for _, w := range wraps {
			if w.Kind == "hub" {
				hubs++
				if w.ID != h2 || w.WrappedUVK != "sealed-"+h2 {
					t.Fatalf("hub wrap not replaced: %+v", w)
				}
			}
		}
		if hubs != 1 || len(wraps) != 3 {
			t.Fatalf("hub wrap count %d, wraps %d", hubs, len(wraps))
		}
		for i := 0; i < contracts.PVMaxNodeWraps; i++ {
			if err := pv.PVPutKeywrap(ctx, uid, contracts.PVKeywrap{ID: id(), Kind: "node", Params: "{}", WrappedUVK: "n", CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		if err := pv.PVPutKeywrap(ctx, uid, contracts.PVKeywrap{ID: id(), Kind: "node", Params: "{}", WrappedUVK: "n"}); !errors.Is(err, contracts.ErrPVLimit) {
			t.Fatalf("node wrap cap: %v", err)
		}
		// Devices.
		for i := 0; i < contracts.PVMaxDevices-1; i++ {
			if err := pv.PVAddDevice(ctx, uid, contracts.PVDevice{ID: id(), Name: "d", PubSPKI: "s", CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		if err := pv.PVAddDevice(ctx, uid, contracts.PVDevice{ID: id(), Name: "d", PubSPKI: "s"}); !errors.Is(err, contracts.ErrPVLimit) {
			t.Fatalf("device cap: %v", err)
		}
		devs, _ := pv.PVListDevices(ctx, uid)
		if err := pv.PVRevokeDevice(ctx, uid, devs[0].ID, now+1); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVRevokeDevice(ctx, uid, devs[0].ID, now+1); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("double revoke: %v", err)
		}
		if d, _ := pv.PVGetDevice(ctx, uid, devs[0].ID); d.RevokedAt != now+1 {
			t.Fatalf("revoked_at %d", d.RevokedAt)
		}
		if err := pv.PVTouchDevice(ctx, uid, devs[1].ID, now+9); err != nil {
			t.Fatal(err)
		}
		if d, _ := pv.PVGetDevice(ctx, uid, devs[1].ID); d.LastUsedAt != now+9 || d.RevokedAt != 0 {
			t.Fatalf("%+v", d)
		}
	})

	t.Run("ItemsVersionsTombstonesSites", func(t *testing.T) {
		uid := user(t)
		setup(t, uid)
		a := id()
		if r := put(t, uid, a, 0, "ik", "s1", "s2"); r.Item.Version != 1 || !r.IKChanged {
			t.Fatalf("%+v", r)
		}
		var vc *contracts.PVVersionConflict
		_, err := pv.PVWriteItem(ctx, uid, contracts.PVItemWrite{ID: a, Type: "env", ExpectVersion: 0, CT: []byte{1}, WrappedIK: "ik", Now: now})
		if !errors.As(err, &vc) || vc.Current != 1 {
			t.Fatalf("create twice: %v", err)
		}
		if r := put(t, uid, a, 1, "ik", "s2"); r.Item.Version != 2 || r.IKChanged {
			t.Fatalf("%+v", r)
		}
		_, err = pv.PVWriteItem(ctx, uid, contracts.PVItemWrite{ID: a, Type: "env", ExpectVersion: 1, CT: []byte{1}, WrappedIK: "ik", Now: now})
		if !errors.As(err, &vc) || vc.Current != 2 {
			t.Fatalf("stale: %v", err)
		}
		if _, err = pv.PVWriteItem(ctx, uid, contracts.PVItemWrite{ID: a, Type: "note", ExpectVersion: 2, CT: []byte{1}, WrappedIK: "ik", Now: now}); !errors.Is(err, contracts.ErrConflict) || errors.As(err, &vc) {
			t.Fatalf("type change: %v", err)
		}
		got, err := pv.PVGetItem(ctx, uid, a)
		if err != nil || len(got.Sites) != 1 || got.Sites[0] != "s2" || string(got.CT) != "\x01\x02\x03" || got.Size != 3 {
			t.Fatalf("%+v %v", got, err)
		}
		list, _ := pv.PVListItems(ctx, uid, "env", 0)
		if len(list) != 1 || len(list[0].Sites) != 1 {
			t.Fatalf("%+v", list)
		}
		if l, _ := pv.PVListItems(ctx, uid, "login", 0); len(l) != 0 {
			t.Fatalf("type filter: %+v", l)
		}
		if _, _, err := pv.PVDeleteItem(ctx, uid, a, 1, now); !errors.As(err, &vc) {
			t.Fatalf("delete wrong version: %v", err)
		}
		_, tomb, err := pv.PVDeleteItem(ctx, uid, a, 2, now+10)
		if err != nil || tomb != 3 {
			t.Fatalf("delete: %d %v", tomb, err)
		}
		if l, _ := pv.PVListItems(ctx, uid, "", 0); len(l) != 0 {
			t.Fatal("tombstone in plain list")
		}
		l, _ := pv.PVListItems(ctx, uid, "", now+5)
		if len(l) != 1 || !l[0].Deleted || l[0].Version != 3 || len(l[0].CT) != 0 {
			t.Fatalf("since list %+v", l)
		}
		if err := pv.PVCleanup(ctx, now+31*86400); err != nil {
			t.Fatal(err)
		}
		if _, err := pv.PVGetItem(ctx, uid, a); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("old tombstone kept: %v", err)
		}
	})

	t.Run("Grants", func(t *testing.T) {
		uid := user(t)
		setup(t, uid)
		n1, n2 := node(t, uid), node(t, uid)
		iid := id()
		put(t, uid, iid, 0, "ik1")
		var vc *contracts.PVVersionConflict
		if err := pv.PVPutGrant(ctx, uid, contracts.PVGrant{ItemID: iid, NodeID: n1, SealedIK: "s"}, 9, now); !errors.As(err, &vc) {
			t.Fatalf("stale grant: %v", err)
		}
		for _, n := range []string{n1, n2} {
			if err := pv.PVPutGrant(ctx, uid, contracts.PVGrant{ItemID: iid, NodeID: n, SealedIK: "s-" + n}, 1, now); err != nil {
				t.Fatal(err)
			}
		}
		if err := pv.PVSetGrantState(ctx, uid, iid, n1, "applied", 1, "", now); err != nil {
			t.Fatal(err)
		}
		gs, _ := pv.PVGrantsForNode(ctx, uid, n1)
		if len(gs) != 1 || gs[0].State != "applied" || gs[0].SealedIK != "s-"+n1 {
			t.Fatalf("%+v", gs)
		}
		r := put(t, uid, iid, 1, "ik1")
		if len(r.GrantNodes) != 2 {
			t.Fatalf("grant nodes %v", r.GrantNodes)
		}
		// A stale ack must not mark the re-queued grant applied.
		_ = pv.PVSetGrantState(ctx, uid, iid, n1, "applied", 1, "", now)
		gs, _ = pv.PVGrantsForItem(ctx, uid, iid)
		for _, g := range gs {
			if g.State != "queued" {
				t.Fatalf("grant %+v", g)
			}
		}
		if r := put(t, uid, iid, 2, "ik2"); !r.IKChanged {
			t.Fatal("ik change missed")
		}
		gs, _ = pv.PVListGrants(ctx, uid)
		for _, g := range gs {
			if g.Error != contracts.PVGrantRekeyPending {
				t.Fatalf("grant after rotation %+v", g)
			}
		}
		if err := pv.PVPutGrant(ctx, uid, contracts.PVGrant{ItemID: iid, NodeID: n2, SealedIK: "new"}, 3, now); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVDeleteGrant(ctx, uid, iid, n1); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVDeleteGrant(ctx, uid, iid, n1); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("double delete: %v", err)
		}
		nodes, _, err := pv.PVDeleteItem(ctx, uid, iid, 3, now)
		if err != nil || len(nodes) != 1 || nodes[0] != n2 {
			t.Fatalf("%v %v", nodes, err)
		}
		if gs, _ := pv.PVListGrants(ctx, uid); len(gs) != 0 {
			t.Fatalf("grants survived: %+v", gs)
		}
		// Node keys.
		if err := pv.PVUpsertNodeKey(ctx, uid, contracts.PVNodeKey{NodeID: n1, VaultPub: "p1", FP: "f1", UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVUpsertNodeKey(ctx, uid, contracts.PVNodeKey{NodeID: n1, VaultPub: "p2", FP: "f2", UpdatedAt: now + 1}); err != nil {
			t.Fatal(err)
		}
		ks, _ := pv.PVListNodeKeys(ctx, uid)
		if len(ks) != 1 || ks[0].VaultPub != "p2" || ks[0].UpdatedAt != now+1 {
			t.Fatalf("%+v", ks)
		}
	})

	t.Run("PeerDeliveries", func(t *testing.T) {
		uid := user(t)
		setup(t, uid)
		from, to := node(t, uid), node(t, uid)
		pid := id()
		for i := 0; i < 3; i++ { // idempotent by (to_node, id)
			if err := pv.PVPeerPut(ctx, uid, contracts.PVPeerItem{ID: pid, FromNode: from, ToNode: to, Sealed: "s", CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		if rows, _ := pv.PVPeerList(ctx, uid, to, 10); len(rows) != 1 || rows[0].ID != pid || rows[0].FromNode != from || rows[0].Sealed != "s" || rows[0].CreatedAt != now {
			t.Fatalf("peer rows %+v", rows)
		}
		if rows, _ := pv.PVPeerList(ctx, uid, from, 10); len(rows) != 0 {
			t.Fatalf("rows leaked to another node: %+v", rows)
		}
		// Rows older than the keep window are dropped by the next put to that target.
		old := id()
		if err := pv.PVPeerPut(ctx, uid, contracts.PVPeerItem{ID: old, FromNode: from, ToNode: to, Sealed: "s", CreatedAt: now - contracts.PVPeerKeep - 100}); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVPeerPut(ctx, uid, contracts.PVPeerItem{ID: id(), FromNode: from, ToNode: to, Sealed: "s", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		rows, _ := pv.PVPeerList(ctx, uid, to, 10)
		if len(rows) != 2 {
			t.Fatalf("expired row kept: %+v", rows)
		}
		for _, r := range rows {
			if r.ID == old {
				t.Fatal("expired row kept")
			}
		}
		if err := pv.PVPeerDelete(ctx, uid, to, pid); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVPeerDelete(ctx, uid, to, pid); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatal(err)
		}
		if err := pv.PVPeerPut(ctx, uid, contracts.PVPeerItem{ID: id(), FromNode: from, ToNode: to, Sealed: strings.Repeat("a", contracts.PVMaxPeerSealed+1), CreatedAt: now}); !errors.Is(err, contracts.ErrPVLimit) {
			t.Fatalf("oversize: %v", err)
		}
		// Exactly 64 KiB of ciphertext is still accepted (the node takes up to that), one more base64 char is not.
		big := id()
		if err := pv.PVPeerPut(ctx, uid, contracts.PVPeerItem{ID: big, FromNode: from, ToNode: to, Sealed: strings.Repeat("a", contracts.PVMaxPeerSealed), CreatedAt: now}); err != nil {
			t.Fatalf("64 KiB peer box refused: %v", err)
		}
		if err := pv.PVPeerDelete(ctx, uid, to, big); err != nil {
			t.Fatal(err)
		}
		// Cap per target.
		for i := 0; i < contracts.PVMaxPeer; i++ {
			err := pv.PVPeerPut(ctx, uid, contracts.PVPeerItem{ID: id(), FromNode: from, ToNode: to, Sealed: "s", CreatedAt: now})
			if i < contracts.PVMaxPeer-1 && err != nil {
				t.Fatalf("put %d: %v", i, err)
			}
			if i == contracts.PVMaxPeer-1 && !errors.Is(err, contracts.ErrPVLimit) {
				t.Fatalf("cap not enforced: %v", err)
			}
		}
	})

	t.Run("InboxHandshakeOpenRecovery", func(t *testing.T) {
		uid := user(t)
		setup(t, uid)
		n := node(t, uid)
		in := id()
		for i := 0; i < 3; i++ {
			if err := pv.PVInboxPut(ctx, uid, contracts.PVInboxItem{ID: in, NodeID: n, Sealed: "s", CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		if rows, _ := pv.PVInboxList(ctx, uid); len(rows) != 1 {
			t.Fatalf("inbox %+v", rows)
		}
		if err := pv.PVInboxDelete(ctx, uid, in); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVInboxDelete(ctx, uid, in); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatal(err)
		}
		// Handshake single use.
		h := contracts.PVHandshake{ID: id(), UserID: uid, SessionID: "s", DeviceID: "d", Challenge: "c", Origin: "o", CreatedAt: now, ExpiresAt: now + 30}
		if err := pv.PVCreateHandshake(ctx, h); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVUseHandshake(ctx, uid, h.ID, now, "sig"); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVUseHandshake(ctx, uid, h.ID, now+1, "sig2"); !errors.Is(err, contracts.ErrPVHandshakeUsed) {
			t.Fatalf("second use: %v", err)
		}
		got, _ := pv.PVGetHandshake(ctx, uid, h.ID)
		if !got.Used || got.SigHash != "sig" || got.UsedAt != now {
			t.Fatalf("%+v", got)
		}
		if _, err := pv.PVGetHandshake(ctx, "someone-else", h.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatal("handshake visible to another user")
		}
		// Open rows live and die with the session and the lock.
		sid := id() + id()
		if err := acct.CreateSession(ctx, accountstore.Session{ID: sid, UserID: uid, CreatedAt: time.Now(), LastSeen: time.Now()}, 10, time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVSetOpen(ctx, contracts.PVOpen{SessionID: sid, UserID: uid, Scope: "open", OpenUntil: now + 600, DeviceID: "d"}); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVSetOpen(ctx, contracts.PVOpen{SessionID: sid, UserID: uid, Scope: "enroll", OpenUntil: now + 700}); err != nil {
			t.Fatal(err)
		}
		if o, err := pv.PVGetOpen(ctx, sid); err != nil || o.Scope != "enroll" || o.OpenUntil != now+700 {
			t.Fatalf("%+v %v", o, err)
		}
		if err := pv.PVLockVault(ctx, uid, "replay", now); err != nil {
			t.Fatal(err)
		}
		if _, err := pv.PVGetOpen(ctx, sid); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatal("open row survived the lock")
		}
		// Recovery.
		r := contracts.PVRecovery{ID: id(), NodeID: n, Status: "pending", SealedRequest: "sr", AttemptsLeft: 5, ReadyAt: now + 86400, CancelHash: "h", CreatedAt: now}
		if err := pv.PVCreateRecovery(ctx, uid, r); err != nil {
			t.Fatal(err)
		}
		if err := pv.PVUpdateRecovery(ctx, uid, r.ID, "ready", "sealed", 3, 0, now); err != nil {
			t.Fatal(err)
		}
		rec, err := pv.PVLatestRecovery(ctx, uid)
		if err != nil || rec.Status != "ready" || rec.SealedUVK != "sealed" || rec.AttemptsLeft != 3 || rec.ReadyAt != r.ReadyAt || rec.CancelHash != "h" {
			t.Fatalf("%+v %v", rec, err)
		}
		if err := pv.PVUpdateRecovery(ctx, uid, r.ID, "cancelled", "", -1, 0, now+5); err != nil {
			t.Fatal(err)
		}
		if rec, _ = pv.PVGetRecovery(ctx, uid, r.ID); rec.Status != "cancelled" || rec.ResolvedAt != now+5 {
			t.Fatalf("%+v", rec)
		}
	})

	t.Run("AccountSecurity", func(t *testing.T) {
		uid := user(t)
		if e, err := as.ASGetEmail(ctx, uid); err != nil || e.Email != "" || e.VerifiedAt != 0 {
			t.Fatalf("%+v %v", e, err)
		}
		if err := as.ASSetPendingEmail(ctx, uid, "a@b.c", now); err != nil {
			t.Fatal(err)
		}
		if e, _ := as.ASGetEmail(ctx, uid); e.Email != "" || e.PendingEmail != "a@b.c" {
			t.Fatalf("%+v", e)
		}
		if addr, err := as.ASVerifyEmail(ctx, uid, now+1); err != nil || addr != "a@b.c" {
			t.Fatalf("%q %v", addr, err)
		}
		if e, _ := as.ASGetEmail(ctx, uid); e.Email != "a@b.c" || e.VerifiedAt != now+1 || e.PendingEmail != "" {
			t.Fatalf("%+v", e)
		}
		// OTPs.
		o1 := contracts.AccountOTP{ID: id(), UserID: uid, Purpose: "reverify", Target: "t", CodeHash: "h1", ExpiresAt: now + 600, CreatedAt: now}
		o2 := o1
		o2.ID, o2.CodeHash = id(), "h2"
		if err := as.ASCreateOTP(ctx, o1); err != nil {
			t.Fatal(err)
		}
		if err := as.ASCreateOTP(ctx, o2); err != nil {
			t.Fatal(err)
		}
		lo, err := as.ASLatestOTP(ctx, uid, "reverify", now)
		if err != nil || lo.ID != o2.ID || lo.CodeHash != "h2" || lo.Attempts != 0 {
			t.Fatalf("%+v %v", lo, err)
		}
		if n, err := as.ASBumpOTP(ctx, o2.ID); err != nil || n != 1 {
			t.Fatalf("%d %v", n, err)
		}
		if _, err := as.ASLatestOTP(ctx, uid, "reverify", now+601); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("expired otp: %v", err)
		}
		if ok, _ := as.ASUseOTP(ctx, o2.ID, now); !ok {
			t.Fatal("use otp")
		}
		if ok, _ := as.ASUseOTP(ctx, o2.ID, now); ok {
			t.Fatal("otp used twice")
		}
		if _, err := as.ASLatestOTP(ctx, uid, "reverify", now); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("used otp still latest: %v", err)
		}
		// TOTP, steps, backup codes.
		if err := as.ASPutTOTP(ctx, uid, []byte("enc1"), now); err != nil {
			t.Fatal(err)
		}
		if err := as.ASPutTOTP(ctx, uid, []byte("enc2"), now); err != nil {
			t.Fatalf("replacing a pending secret: %v", err)
		}
		if tt, _ := as.ASGetTOTP(ctx, uid); string(tt.SecretEnc) != "enc2" || tt.ConfirmedAt != 0 {
			t.Fatalf("%+v", tt)
		}
		if ok, _ := as.ASAdvanceTOTPStep(ctx, uid, 5); ok {
			t.Fatal("advanced an unconfirmed secret")
		}
		if err := as.ASConfirmTOTP(ctx, uid, 100, now); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			step int64
			want bool
		}{{100, false}, {99, false}, {101, true}, {101, false}} {
			if got, _ := as.ASAdvanceTOTPStep(ctx, uid, c.step); got != c.want {
				t.Fatalf("advance %d = %v", c.step, got)
			}
		}
		if err := as.ASPutTOTP(ctx, uid, []byte("x"), now); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("replace confirmed: %v", err)
		}
		if err := as.ASReplaceBackupCodes(ctx, uid, []string{"b1", "b2", "b3"}); err != nil {
			t.Fatal(err)
		}
		if ok, _ := as.ASUseBackupCode(ctx, uid, "b1", now); !ok {
			t.Fatal("backup code")
		}
		if ok, _ := as.ASUseBackupCode(ctx, uid, "b1", now); ok {
			t.Fatal("backup code reused")
		}
		if n, _ := as.ASBackupCodesLeft(ctx, uid); n != 2 {
			t.Fatalf("left %d", n)
		}
		if err := as.ASDeleteTOTP(ctx, uid); err != nil {
			t.Fatal(err)
		}
		if n, _ := as.ASBackupCodesLeft(ctx, uid); n != 0 {
			t.Fatal("codes survived")
		}
		if _, err := as.ASGetTOTP(ctx, uid); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("%v", err)
		}
		// Passkeys and challenges.
		pk := contracts.AccountPasskey{ID: "cred1", Name: "k", PublicKey: []byte{9, 9}, SignCount: 1, Transports: `["usb"]`, AAGUID: "aa:29", PRF: true, CreatedAt: now}
		if err := as.ASAddPasskey(ctx, uid, pk); err != nil {
			t.Fatal(err)
		}
		if err := as.ASAddPasskey(ctx, uid, pk); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("duplicate passkey: %v", err)
		}
		if err := as.ASUpdatePasskeyUse(ctx, uid, "cred1", 7, now+3); err != nil {
			t.Fatal(err)
		}
		pks, _ := as.ASListPasskeys(ctx, uid)
		if len(pks) != 1 || pks[0].SignCount != 7 || pks[0].LastUsedAt != now+3 || !pks[0].PRF || string(pks[0].PublicKey) != "\x09\x09" || pks[0].AAGUID != "aa:29" {
			t.Fatalf("%+v", pks)
		}
		if err := as.ASDeletePasskey(ctx, uid, "cred1"); err != nil {
			t.Fatal(err)
		}
		if err := as.ASDeletePasskey(ctx, uid, "cred1"); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatal(err)
		}
		c := contracts.AccountChallenge{ID: id(), UserID: uid, Kind: "passkey_register", Data: "d", ExpiresAt: now + 300}
		if err := as.ASPutChallenge(ctx, c); err != nil {
			t.Fatal(err)
		}
		if _, err := as.ASTakeChallenge(ctx, uid, c.ID, "passkey_assert", now); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("wrong kind: %v", err)
		}
		if _, err := as.ASTakeChallenge(ctx, uid, c.ID, "passkey_register", now+301); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("expired: %v", err)
		}
		if got, err := as.ASTakeChallenge(ctx, uid, c.ID, "passkey_register", now); err != nil || got.Data != "d" {
			t.Fatalf("%+v %v", got, err)
		}
		if _, err := as.ASTakeChallenge(ctx, uid, c.ID, "passkey_register", now); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("second take: %v", err)
		}
	})

	t.Run("DeleteAccountPurges", func(t *testing.T) {
		uid := user(t)
		setup(t, uid)
		n := node(t, uid)
		iid := id()
		put(t, uid, iid, 0, "ik", "site")
		_ = pv.PVPutGrant(ctx, uid, contracts.PVGrant{ItemID: iid, NodeID: n, SealedIK: "s"}, 1, now)
		_ = pv.PVUpsertNodeKey(ctx, uid, contracts.PVNodeKey{NodeID: n, VaultPub: "p", FP: "f", UpdatedAt: now})
		_ = pv.PVInboxPut(ctx, uid, contracts.PVInboxItem{ID: id(), NodeID: n, Sealed: "s", CreatedAt: now})
		_ = pv.PVPeerPut(ctx, uid, contracts.PVPeerItem{ID: id(), FromNode: n, ToNode: n, Sealed: "s", CreatedAt: now})
		_ = pv.PVCreateHandshake(ctx, contracts.PVHandshake{ID: id(), UserID: uid, SessionID: "s", DeviceID: "d", Challenge: "c", Origin: "o", CreatedAt: now, ExpiresAt: now + 30})
		_ = pv.PVCreateRecovery(ctx, uid, contracts.PVRecovery{ID: id(), NodeID: n, Status: "pending", SealedRequest: "r", AttemptsLeft: 5, ReadyAt: now, CreatedAt: now})
		_ = as.ASSetPendingEmail(ctx, uid, "a@b.c", now)
		_ = as.ASPutTOTP(ctx, uid, []byte("e"), now)
		_ = as.ASReplaceBackupCodes(ctx, uid, []string{"h"})
		_ = as.ASAddPasskey(ctx, uid, contracts.AccountPasskey{ID: "c", Name: "k", PublicKey: []byte{1}, CreatedAt: now})
		_ = as.ASPutChallenge(ctx, contracts.AccountChallenge{ID: id(), UserID: uid, Kind: "passkey_register", Data: "d", ExpiresAt: now + 300})
		if err := acct.DeleteUserData(ctx, uid); err != nil {
			t.Fatalf("delete user data: %v", err)
		}
		if _, err := pv.PVGetState(ctx, uid); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("state survived: %v", err)
		}
		if l, _ := pv.PVListItems(ctx, uid, "", 1); len(l) != 0 {
			t.Fatal("items survived")
		}
		if l, _ := pv.PVListGrants(ctx, uid); len(l) != 0 {
			t.Fatal("grants survived")
		}
		if l, _ := pv.PVInboxList(ctx, uid); len(l) != 0 {
			t.Fatal("inbox survived")
		}
		if l, _ := pv.PVPeerList(ctx, uid, n, 10); len(l) != 0 {
			t.Fatal("peer deliveries survived")
		}
		if l, _ := pv.PVListNodeKeys(ctx, uid); len(l) != 0 {
			t.Fatal("node keys survived")
		}
		if _, err := pv.PVLatestRecovery(ctx, uid); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatal("recovery survived")
		}
		if _, err := as.ASGetTOTP(ctx, uid); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatal("totp survived")
		}
		if l, _ := as.ASListPasskeys(ctx, uid); len(l) != 0 {
			t.Fatal("passkeys survived")
		}
		if n, _ := as.ASBackupCodesLeft(ctx, uid); n != 0 {
			t.Fatal("backup codes survived")
		}
		if e, _ := as.ASGetEmail(ctx, uid); e.PendingEmail != "" || e.Email != "" {
			t.Fatal("email record survived")
		}
	})
}
