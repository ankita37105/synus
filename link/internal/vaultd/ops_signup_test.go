package vaultd

import (
	"strings"
	"testing"
	"time"
)

func pendingCount(t *testing.T, e *tenv) int {
	t.Helper()
	ids, _ := e.d.S.pendingIDs()
	return len(ids)
}

func TestSaveLoginReplacesAndSignup(t *testing.T) {
	e := newEnv(t)
	e.grant()
	// A caller-chosen signup_id is ignored; signup:true makes the vault draw its own.
	r1 := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example/signup", "username": "me@x.test",
		"password": "pw-ONE", "signup_id": "sg_1", "signup": true, "notes": "  created for the demo  "})
	sid, _ := r1["signup_id"].(string)
	if sid == "" || sid == "sg_1" || !signupIDRe.MatchString(sid) || r1["replaced"] != false || r1["queued_to_inbox"] != true {
		t.Fatalf("%v", r1)
	}
	pid := r1["pending_id"].(string)
	frames := e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any)
	fr0 := frames[0].(map[string]any)
	pl := openInbox(t, e, fr0)["payload"].(map[string]any)
	if pl["signup_id"] != sid || pl["signup_rev"] != float64(1) || pl["notes"] != "created for the demo" || pl["password"] != "pw-ONE" {
		t.Fatalf("%v", pl)
	}
	// The signup id is independent of every id the hub sees: not the pending id, not the inbox row id.
	rowID := fr0["data"].(map[string]any)["id"].(string)
	if sid == strings.TrimPrefix(pid, "p_") || sid == rowID {
		t.Fatalf("signup id %q derived from pending id %q / row id %q", sid, pid, rowID)
	}

	// no signup flag: no signup id at all (result and payload omit it)
	r0 := e.must(agentPeer, "save_login", map[string]any{"origin": "https://other.example", "username": "u", "password": "p", "signup_id": "forced"})
	if _, has := r0["signup_id"]; has {
		t.Fatalf("%v", r0)
	}
	frames = e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any)
	for _, f := range frames {
		pl0 := openInbox(t, e, f.(map[string]any))["payload"].(map[string]any)
		if pl0["origin"] == "https://other.example" {
			if _, has := pl0["signup_id"]; has {
				t.Fatalf("payload carries a signup id: %v", pl0)
			}
			if _, has := pl0["signup_rev"]; has {
				t.Fatalf("payload carries a signup rev: %v", pl0)
			}
		}
	}

	// two signups never share an id
	rb := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "second", "password": "x", "signup": true})
	if rb["signup_id"] == sid || rb["signup_id"] == "" {
		t.Fatalf("%v", rb)
	}

	// replace: same id, new password, rev goes up, re-queued under a fresh inbox row id
	r2 := e.must(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me@x.test",
		"password": "pw-TWO", "replaces": pid, "signup_id": "ignored-again"})
	if r2["pending_id"] != pid || r2["replaced"] != true || r2["signup_id"] != sid || r2["queued_to_inbox"] != true {
		t.Fatalf("%v", r2)
	}
	frames = e.must(linkPeer, "pull_outbox", map[string]any{})["frames"].([]any)
	lastF := frames[len(frames)-1].(map[string]any)
	last := openInbox(t, e, lastF)["payload"].(map[string]any)
	if last["password"] != "pw-TWO" || last["signup_id"] != sid || last["signup_rev"] != float64(2) || last["notes"] != "created for the demo" {
		t.Fatalf("%v", last)
	}
	if lastF["data"].(map[string]any)["id"] == rowID {
		t.Fatal("replace reused the inbox row id")
	}
	p, err := e.d.S.loadPending(strings.TrimPrefix(pid, "p_"))
	if err != nil || p.Password != "pw-TWO" || p.UpdatedAt == 0 || p.CreatedAt == 0 || p.SignupID != sid || p.SignupRev != 2 {
		t.Fatalf("%v %+v", err, p)
	}
	if pendingCount(t, e) != 3 {
		t.Fatalf("replace added a record")
	}

	// replacing a login that never had a signup id does not invent one from the pending id
	pl1 := strings.TrimPrefix(r0["pending_id"].(string), "p_")
	r3 := e.must(agentPeer, "save_login", map[string]any{"origin": "https://other.example", "username": "u", "password": "p2", "replaces": r0["pending_id"], "signup": true})
	if _, has := r3["signup_id"]; has || r3["replaced"] != true {
		t.Fatalf("%v", r3)
	}
	if q, _ := e.d.S.loadPending(pl1); q.SignupID != "" || q.SignupRev != 0 {
		t.Fatalf("%+v", q)
	}

	// mismatches
	bad := "bad_request"
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "someone@else", "password": "x", "replaces": pid}, bad)
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://evil.example", "username": "me@x.test", "password": "x", "replaces": pid}, bad)
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me@x.test", "password": "x", "replaces": "p_AAAAAAAAAAAAAAAAAAAAAA"}, bad)
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me@x.test", "password": "x", "replaces": "nonsense"}, bad)
	e.wantErr(agentPeer, "save_login", map[string]any{"origin": "https://acme.example", "username": "me@x.test", "password": "x", "notes": strings.Repeat("n", 501)}, bad)
}

func TestPendingDedupedBySyncedLogin(t *testing.T) {
	e := newEnv(t)
	e.grant()
	e.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "bob", "password": "pw-SENTINEL-1234", "notes": "why"})
	e.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "alice", "password": "pw-B"})
	l := e.must(agentPeer, "list", map[string]any{})["items"].([]any)
	if len(l) != 2 {
		t.Fatalf("%v", l)
	}
	// the user's unlock syncs a login with the same origin+username: the pending twin goes at put time
	e.must(linkPeer, "pv_put", e.putArgs(idLogin, "login", 1, loginPayload()))
	if pendingCount(t, e) != 1 {
		t.Fatalf("pending after put: %d", pendingCount(t, e))
	}
	l = e.must(agentPeer, "list", map[string]any{})["items"].([]any)
	if len(l) != 2 {
		t.Fatalf("%v", l)
	}

	// a twin that appears without a put (older record) is hidden and shredded by list
	e2 := newEnv(t)
	e2.grant()
	e2.must(linkPeer, "pv_put", e2.putArgs(idLogin, "login", 1, loginPayload()))
	rec := &pendingRec{Origin: "https://shop.example", Username: "bob", Password: "pw-SENTINEL-1234", Label: "Shop", CreatedAt: time.Now().Unix()}
	if err := e2.d.S.savePending(newID(), rec); err != nil {
		t.Fatal(err)
	}
	l = e2.must(agentPeer, "list", map[string]any{})["items"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["node_pending"] == true {
		t.Fatalf("%v", l)
	}
	if pendingCount(t, e2) != 0 {
		t.Fatal("twin not shredded by list")
	}
}

func TestSweepKeepsUnsyncedPending(t *testing.T) {
	e := newEnv(t)
	e.grant()
	now := time.Now()
	e.d.Now = func() time.Time { return now }
	e.must(agentPeer, "save_login", map[string]any{"origin": "https://keep.example", "username": "k", "password": "pw-K"})
	e.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "bob", "password": "pw-SENTINEL-1234"})
	e.must(agentPeer, "save_login", map[string]any{"origin": "https://old.example", "username": "o", "password": "pw-O"})
	now = now.Add(31 * 24 * time.Hour)
	// Put the synced twin directly in the store so the put-time dedupe does not remove the pending one first.
	args := e.putArgs(idLogin, "login", 1, loginPayload())
	_ = args
	e.d.Now = func() time.Time { return now.Add(-31 * 24 * time.Hour) }
	e.must(linkPeer, "pv_put", args)
	// the put already dedupes the shop one; re-add it as an unsynced-looking leftover
	if pendingCount(t, e) != 2 {
		t.Fatalf("pending after put: %d", pendingCount(t, e))
	}
	if err := e.d.S.savePending(newID(), &pendingRec{Origin: "https://shop.example", Username: "bob", Password: "pw-SENTINEL-1234",
		Label: "Shop", CreatedAt: now.Add(-31 * 24 * time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	e.d.Now = func() time.Time { return now }
	e.d.sweepPending()
	if pendingCount(t, e) != 2 {
		t.Fatalf("sweep left %d, want 2 (unsynced kept, synced removed)", pendingCount(t, e))
	}
	// past the hard cap everything goes
	e.d.Now = func() time.Time { return now.Add(400 * 24 * time.Hour) }
	e.d.sweepPending()
	if pendingCount(t, e) != 0 {
		t.Fatalf("hard cap left %d", pendingCount(t, e))
	}
}
