package vaultd

import (
	"os"
	"strings"
	"testing"
	"time"
)

// syncedLoginArgs is a pv.put of a login the browser imported from an agent signup.
func syncedLoginArgs(e *tenv, origin, user, pw, signupID string, rev int) map[string]any {
	p := loginPayload()
	p["origins"], p["username"], p["password"], p["url"] = []any{origin}, user, pw, origin
	if signupID != "" {
		p["signup_id"], p["signup_rev"] = signupID, rev
	}
	return e.putArgs(idLogin, "login", 1, p)
}

func resultOf(r Response) map[string]any {
	m, _ := r.Result.(map[string]any)
	return m
}

func TestSignupIDIsNeverTheHubVisibleId(t *testing.T) {
	a, _ := peerPair(t)
	r := a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "u", "password": "pw", "signup": true})
	sid := r["signup_id"].(string)
	rowIDs := map[string]bool{strings.TrimPrefix(r["pending_id"].(string), "p_"): true}
	for _, f := range a.must(linkPeer, "pull_outbox", map[string]any{"max": 200})["frames"].([]any) {
		rowIDs[f.(map[string]any)["data"].(map[string]any)["id"].(string)] = true
	}
	if rowIDs[sid] {
		t.Fatalf("signup id %q equals an id the hub sees", sid)
	}
	// And the peer copy carries that secret id, not a derived one.
	if p, _ := a.d.S.loadPending(strings.TrimPrefix(r["pending_id"].(string), "p_")); p.SignupID != sid {
		t.Fatalf("%+v", p)
	}
}

func TestPeerCopyCarriesSignupSecretAndRev(t *testing.T) {
	a, b := peerPair(t)
	r := a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "u", "password": "pw-1", "signup": true})
	f1 := peerFrames(t, a)
	if resp := deliver(b, "n_1", f1[0], 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	a.d.Now = laterBy(a, 5)
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "u", "password": "pw-2", "replaces": r["pending_id"]})
	if resp := deliver(b, "n_1", peerFrames(t, a)[0], 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	ids, _ := b.d.S.pendingIDs()
	p, _ := b.d.S.loadPending(ids[0])
	if len(ids) != 1 || p.SignupID != r["signup_id"] || p.SignupRev != 2 || p.Password != "pw-2" {
		t.Fatalf("%d %+v", len(ids), p)
	}
}

func TestReplacesRefusesPeerRecord(t *testing.T) {
	a, b := peerPair(t)
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "u", "password": "pw", "signup": true})
	if resp := deliver(b, "n_1", peerFrames(t, a)[0], 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	ids, _ := b.d.S.pendingIDs()
	before, _ := b.d.S.loadPending(ids[0])
	resp := b.call(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "u", "password": "mine", "replaces": "p_" + ids[0]})
	if resp.OK || resp.Error.Code != "bad_request" || !strings.Contains(resp.Error.Message, "another server") {
		t.Fatalf("%+v", resp)
	}
	if after, _ := b.d.S.loadPending(ids[0]); after.Password != before.Password {
		t.Fatal("peer record was changed")
	}
}

func TestPeerReplayRejectedAfterRecordRemoved(t *testing.T) {
	for _, name := range []string{"with signup id", "without signup id"} {
		t.Run(name, func(t *testing.T) {
			a, b := peerPair(t)
			args := map[string]any{"origin": "https://shop.example", "username": "me@x.test", "password": "pw-ONE"}
			if name == "with signup id" {
				args["signup"] = true
			}
			r := a.must(agentPeer, "save_login", args)
			f1 := peerFrames(t, a)[0]
			if resp := deliver(b, "n_1", f1, 1); !resp.OK {
				t.Fatalf("%+v", resp.Error)
			}
			if pendingCount(t, b) != 1 {
				t.Fatal("not stored")
			}
			// The record goes away (user synced it, sweep, manual delete) ...
			ids, _ := b.d.S.pendingIDs()
			if err := shred(b.d.S.pendingPath(ids[0])); err != nil {
				t.Fatal(err)
			}
			// ... the hub replays the old delivery: acknowledged, not stored.
			resp := deliver(b, "n_1", f1, 1)
			if rm := resultOf(resp); !resp.OK || rm["replay"] != true || rm["stored"] != false {
				t.Fatalf("%+v", resp)
			}
			if pendingCount(t, b) != 0 {
				t.Fatal("replayed delivery resurrected the record")
			}
			// The memory survives a daemon restart (it is on disk) and holds no plaintext origin.
			raw, err := os.ReadFile(b.d.S.peerSeenPath())
			if err != nil || strings.Contains(string(raw), "shop.example") || strings.Contains(string(raw), "me@x.test") {
				t.Fatalf("peerseen file: %v", err)
			}
			if st, err := b.d.S.loadPeerSeen(); err != nil || len(st.Entries) != 1 {
				t.Fatalf("%v %+v", err, st)
			}
			// A genuinely newer version (replace on the origin server) is accepted again.
			a.d.Now = laterBy(a, 60)
			a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "me@x.test", "password": "pw-TWO", "replaces": r["pending_id"]})
			if resp := deliver(b, "n_1", peerFrames(t, a)[0], 1); !resp.OK || resultOf(resp)["stored"] != true {
				t.Fatalf("%+v", resp)
			}
			if pendingCount(t, b) != 1 {
				t.Fatal("newer delivery not stored")
			}
			// Same-ts resend of the version already stored is a replay too.
			if resp := deliver(b, "n_1", f1, 1); resultOf(resp)["replay"] != true {
				t.Fatalf("%+v", resp)
			}
		})
	}
}

func TestPeerSeenExpiresAndIsBounded(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	e.d.Now = func() time.Time { return now }
	e.d.S.mu.Lock()
	if err := e.d.peerSeenRecord("old", 5); err != nil {
		t.Fatal(err)
	}
	e.d.S.mu.Unlock()
	now = now.Add(peerSeenKeep - time.Hour) // still kept: more than the hub's 30 day retention
	e.d.S.mu.Lock()
	if err := e.d.peerSeenRecord("new", 6); err != nil {
		t.Fatal(err)
	}
	e.d.S.mu.Unlock()
	if st, _ := e.d.S.loadPeerSeen(); len(st.Entries) != 2 {
		t.Fatalf("%v", st.Entries)
	}
	if peerSeenKeep < 30*24*time.Hour {
		t.Fatal("peer replay memory must outlive the hub's 30 day row retention")
	}
	now = now.Add(2 * time.Hour)
	e.d.S.mu.Lock()
	_ = e.d.peerSeenRecord("newer", 7)
	e.d.S.mu.Unlock()
	if st, _ := e.d.S.loadPeerSeen(); len(st.Entries) != 2 || st.Entries["old"].TS != 0 {
		t.Fatalf("%v", st.Entries)
	}
}

func TestSweepPeerRecordsAfter90Days(t *testing.T) {
	e := newEnv(t)
	e.grant()
	now := time.Now()
	e.d.Now = func() time.Time { return now }
	mk := func(src string, age time.Duration, user string) {
		rec := &pendingRec{Origin: "https://keep.example", Username: user, Password: "pw", Label: "k",
			CreatedAt: now.Add(-age).Unix(), Inboxed: true, Source: src, SourceNode: "n_2"}
		if err := e.d.S.savePending(newID(), rec); err != nil {
			t.Fatal(err)
		}
	}
	day := 24 * time.Hour
	mk("peer", 89*day, "peer89")
	mk("peer", 91*day, "peer91")
	mk("", 91*day, "own91")
	mk("", 366*day, "own366")
	e.d.sweepPending()
	left := map[string]bool{}
	ids, _ := e.d.S.pendingIDs()
	for _, id := range ids {
		p, _ := e.d.S.loadPending(id)
		left[p.Username] = true
	}
	if !left["peer89"] || !left["own91"] || left["peer91"] || left["own366"] || len(left) != 2 {
		t.Fatalf("left: %v", left)
	}
}

func TestDedupeOnlyWhenPasswordsMatch(t *testing.T) {
	e := newEnv(t)
	e.grant()
	// pending with a DIFFERENT password than the synced login with the same origin+username
	r := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me", "password": "pw-NEW", "signup": true})
	e.must(linkPeer, "pv_put", syncedLoginArgs(e, "https://acme.example", "me", "pw-OLD", "", 0))
	if pendingCount(t, e) != 1 {
		t.Fatal("pv_put shredded a pending login with another password")
	}
	l := e.must(agentPeer, "list", map[string]any{})["items"].([]any)
	if len(l) != 2 || pendingCount(t, e) != 1 {
		t.Fatalf("list hid or shredded it: %v", l)
	}
	// the handle still works: fill by pending id finds the record
	if _, err := e.d.S.loadPending(strings.TrimPrefix(r["pending_id"].(string), "p_")); err != nil {
		t.Fatal(err)
	}
	// sweep past 30 days keeps it too
	now := time.Now().Add(40 * 24 * time.Hour)
	e.d.Now = func() time.Time { return now }
	e.d.sweepPending()
	if pendingCount(t, e) != 1 {
		t.Fatal("sweep removed a pending login with another password")
	}
	// (the same password is a duplicate and goes: TestPendingDedupedBySyncedLogin)
}

func TestPeerDeliveryKeptWhenSyncedPasswordDiffers(t *testing.T) {
	a, b := peerPair(t)
	b.must(linkPeer, "pv_put", syncedLoginArgs(b, "https://shop.example", "bob", "pw-OLD", "", 0))
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "bob", "password": "pw-NEW", "signup": true})
	if resp := deliver(b, "n_1", peerFrames(t, a)[0], 1); !resp.OK || resultOf(resp)["stored"] != true {
		t.Fatalf("%+v", resp)
	}
	if pendingCount(t, b) != 1 {
		t.Fatal("peer login with a new password was dropped")
	}
}

func TestReplacesAfterUserImported(t *testing.T) {
	e := newEnv(t)
	e.grant()
	r := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me", "password": "pw-ONE", "signup": true})
	pid, sid := r["pending_id"].(string), r["signup_id"].(string)
	// the user unlocks: the browser syncs the same login (rev 1) and the pending twin goes
	e.must(linkPeer, "pv_put", syncedLoginArgs(e, "https://acme.example", "me", "pw-ONE", sid, 1))
	if pendingCount(t, e) != 0 {
		t.Fatal("same login should have been shredded")
	}
	// the site rejected that password: the agent replaces the (now missing) handle
	r2 := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me", "password": "pw-TWO", "replaces": pid})
	if r2["replaced"] != true || r2["signup_id"] != sid || r2["pending_id"] != pid || r2["queued_to_inbox"] != true {
		t.Fatalf("%v", r2)
	}
	p, err := e.d.S.loadPending(strings.TrimPrefix(pid, "p_"))
	if err != nil || p.Password != "pw-TWO" || p.SignupID != sid || p.SignupRev != 2 {
		t.Fatalf("%v %+v", err, p)
	}
	frames := e.must(linkPeer, "pull_outbox", map[string]any{"max": 50})["frames"].([]any)
	pl := openInbox(t, e, frames[len(frames)-1].(map[string]any))["payload"].(map[string]any)
	if pl["signup_id"] != sid || pl["signup_rev"] != float64(2) || pl["password"] != "pw-TWO" {
		t.Fatalf("%v", pl)
	}
	// it still shows up and is usable (the password differs from the synced item)
	if l := e.must(agentPeer, "list", map[string]any{})["items"].([]any); len(l) != 2 {
		t.Fatalf("%v", l)
	}

	// must match the synced item's origin and username, and the synced item must carry a signup id
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "other", "password": "x", "replaces": "p_AAAAAAAAAAAAAAAAAAAAAA"}, "bad_request")
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://evil.example", "username": "me", "password": "x", "replaces": "p_AAAAAAAAAAAAAAAAAAAAAA"}, "bad_request")
	e2 := newEnv(t)
	e2.grant()
	e2.must(linkPeer, "pv_put", syncedLoginArgs(e2, "https://acme.example", "me", "pw-ONE", "", 0)) // no signup id
	e2.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me", "password": "x", "replaces": "p_AAAAAAAAAAAAAAAAAAAAAA"}, "bad_request")
}

func TestReplacesAfterImportContinuesSyncedRev(t *testing.T) {
	e := newEnv(t)
	e.grant()
	e.must(linkPeer, "pv_put", syncedLoginArgs(e, "https://acme.example", "me", "pw-ONE", "sgABC_-1", 3))
	r := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me", "password": "pw-TWO", "replaces": "p_AAAAAAAAAAAAAAAAAAAAAA"})
	if r["signup_id"] != "sgABC_-1" {
		t.Fatalf("%v", r)
	}
	p, _ := e.d.S.loadPending("AAAAAAAAAAAAAAAAAAAAAA")
	if p == nil || p.SignupRev != 4 {
		t.Fatalf("%+v", p)
	}
}

func TestFlushUsesFreshInboxRowId(t *testing.T) {
	e := newEnv(t)
	// saved before any roster exists
	r := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me", "password": "pw", "signup": true})
	pid := strings.TrimPrefix(r["pending_id"].(string), "p_")
	e.grant()
	frames := e.must(linkPeer, "pull_outbox", map[string]any{"max": 50})["frames"].([]any)
	found := false
	for _, f := range frames {
		fm := f.(map[string]any)
		if fm["type"] != "pv.inbox" {
			continue
		}
		found = true
		if fm["data"].(map[string]any)["id"] == pid {
			t.Fatal("flush reused the pending id as the inbox row id")
		}
		pl := openInbox(t, e, fm)["payload"].(map[string]any)
		if pl["signup_id"] != r["signup_id"] || pl["signup_rev"] != float64(1) {
			t.Fatalf("%v", pl)
		}
	}
	if !found {
		t.Fatal("no inbox frame after the roster arrived")
	}
}

func TestPeerDeliveryIDsAreDeterministicPerVersion(t *testing.T) {
	e := newEnv(t)
	if e.d.S.peerDeliveryID("p1", "n_2", 10) != e.d.S.peerDeliveryID("p1", "n_2", 10) {
		t.Fatal("not deterministic")
	}
	id := e.d.S.peerDeliveryID("p1", "n_2", 10)
	if len(id) != 22 || id == e.d.S.peerDeliveryID("p1", "n_2", 11) || id == e.d.S.peerDeliveryID("p1", "n_3", 10) || id == e.d.S.peerDeliveryID("p2", "n_2", 10) {
		t.Fatalf("collision or bad length: %q", id)
	}
}
