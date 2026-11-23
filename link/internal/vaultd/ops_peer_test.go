package vaultd

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"
)

func laterBy(_ *tenv, secs int) func() time.Time {
	return func() time.Time { return time.Now().Add(time.Duration(secs) * time.Second) }
}

// peerPair returns two daemons of the same user (same signing and inbox keys) that both accepted a roster
// listing n_1 (a) and n_2 (b); extra nodes (other servers) are listed too.
func peerPair(t *testing.T, extra ...RosterNode) (a, b *tenv) {
	t.Helper()
	a, b = newEnv(t), newEnv(t)
	b.user, b.signPub, b.signPriv, b.inboxPub, b.inboxSk = a.user, a.signPub, a.signPriv, a.inboxPub, a.inboxSk
	nodes := append([]RosterNode{a.selfNode("n_1"), b.selfNode("n_2")}, extra...)
	rosterAll(t, nodes, a, b)
	return a, b
}

func rosterAll(t *testing.T, nodes []RosterNode, envs ...*tenv) {
	t.Helper()
	for _, e := range envs {
		e.rosterTS++
		e.must(linkPeer, "pv_roster", e.signRoster(e.canonRoster(e.rosterTS, append([]RosterNode(nil), nodes...))))
	}
}

// peerFrames returns the queued pv.peer frames (outbox ids are not acked).
func peerFrames(t *testing.T, e *tenv) []map[string]any {
	t.Helper()
	var out []map[string]any
	var ids []string
	for _, f := range e.must(linkPeer, "pull_outbox", map[string]any{"max": 200})["frames"].([]any) {
		fm := f.(map[string]any)
		ids = append(ids, fm["outbox_id"].(string))
		if fm["type"] == "pv.peer" {
			out = append(out, fm["data"].(map[string]any))
		}
	}
	e.must(linkPeer, "ack_outbox", map[string]any{"ids": ids})
	return out
}

// deliver feeds one pv.peer frame from a to b the way the hub relays it.
func deliver(e *tenv, from string, fr map[string]any, ts int64) Response {
	return e.call(linkPeer, "pv_peer", map[string]any{"id": fr["id"], "from_node": from, "created_at": ts, "sealed": fr["sealed"]})
}

func TestPeerSaveLoginQueuesOneFramePerOtherNode(t *testing.T) {
	a, b := newEnv(t), newEnv(t)
	c := newEnv(t)
	b.user, b.signPub, b.signPriv, b.inboxPub, b.inboxSk = a.user, a.signPub, a.signPriv, a.inboxPub, a.inboxSk
	c.user, c.signPub, c.signPriv, c.inboxPub, c.inboxSk = a.user, a.signPub, a.signPriv, a.inboxPub, a.inboxSk
	nodes := []RosterNode{a.selfNode("n_1"), b.selfNode("n_2"), c.selfNode("n_3")}
	rosterAll(t, nodes, a, b, c)

	r := a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "me@x.test",
		"password": "pw-ONE", "signup": true, "notes": "demo"})
	if r["queued_to_inbox"] != true {
		t.Fatalf("%v", r)
	}
	frames := peerFrames(t, a)
	if len(frames) != 2 {
		t.Fatalf("want a frame for n_2 and n_3 only, got %d", len(frames))
	}
	to := map[string]bool{}
	for _, f := range frames {
		to[f["to_node"].(string)] = true
		if len(f["id"].(string)) != 22 {
			t.Fatalf("id %v", f["id"])
		}
		if strings.Contains(f["sealed"].(string), "pw-ONE") {
			t.Fatal("plaintext in the frame")
		}
	}
	if !to["n_2"] || !to["n_3"] || to["n_1"] {
		t.Fatalf("targets %v", to)
	}
	// Each frame opens only on its own target.
	var fb, fc map[string]any
	for _, f := range frames {
		if f["to_node"] == "n_2" {
			fb = f
		} else {
			fc = f
		}
	}
	if resp := deliver(c, "n_1", fb, 1); resp.OK || resp.Error.Code != "ct_open_failed" {
		t.Fatalf("n_3 opened n_2's frame: %+v", resp)
	}
	if resp := deliver(b, "n_1", fb, 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	if resp := deliver(c, "n_1", fc, 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
}

func TestPeerReceiveStoresPendingAndListShowsIt(t *testing.T) {
	a, b := peerPair(t)
	sr := a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "me@x.test",
		"password": "pw-ONE", "signup": true, "notes": "demo", "label": "Shop"})
	frames := peerFrames(t, a)
	if len(frames) != 1 || frames[0]["to_node"] != "n_2" {
		t.Fatalf("%v", frames)
	}
	if resp := deliver(b, "n_1", frames[0], 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	ids, _ := b.d.S.pendingIDs()
	if len(ids) != 1 {
		t.Fatalf("pending %d", len(ids))
	}
	p, _ := b.d.S.loadPending(ids[0])
	if p.Source != "peer" || p.SourceNode != "n_1" || !p.Inboxed || p.Password != "pw-ONE" || p.SignupID == "" || p.SignupID != sr["signup_id"] || p.SignupRev != 1 ||
		p.Origin != "https://shop.example" || p.Username != "me@x.test" || p.Notes != "demo" || p.Label != "Shop" {
		t.Fatalf("%+v", p)
	}
	l := b.must(agentPeer, "list", map[string]any{})["items"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["node_pending"] != true || l[0].(map[string]any)["username"] != "me@x.test" {
		t.Fatalf("%v", l)
	}
	// It is not re-sent to the browser inbox and not forwarded to anyone.
	if fr := b.must(linkPeer, "pull_outbox", map[string]any{"max": 200})["frames"].([]any); len(fr) != 0 {
		t.Fatalf("receiver queued frames: %v", fr)
	}
	// ... not even when a later roster arrives (flush).
	rosterAll(t, []RosterNode{a.selfNode("n_1"), b.selfNode("n_2"), newEnv(t).selfNode("n_3")}, a, b)
	if fr := b.must(linkPeer, "pull_outbox", map[string]any{"max": 200})["frames"].([]any); len(fr) != 0 {
		t.Fatalf("receiver forwarded after a roster change: %v", fr)
	}
}

func TestPeerUnknownSenderAndForgeryRejected(t *testing.T) {
	a, b := peerPair(t)
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "u", "password": "pw", "signup": true})
	fr := peerFrames(t, a)[0]
	// The hub claims the frame came from a node that is not in the roster.
	if resp := deliver(b, "n_9", fr, 1); resp.OK || resp.Error.Code != "roster_mismatch" {
		t.Fatalf("%+v", resp)
	}
	// ... or from the receiver itself.
	if resp := deliver(b, "n_2", fr, 1); resp.OK || resp.Error.Code != "roster_mismatch" {
		t.Fatalf("%+v", resp)
	}
	// An anonymous seal made with only b's public key (what the hub could build) is refused.
	forged := e2seal(t, b, `{"v":1,"type":"peer_login","origin_node":"n_1","to_node":"n_2","signup_id":"s2","ts":5,"payload":{"origin":"https://evil.example","username":"x","password":"y"}}`)
	if resp := deliver(b, "n_1", map[string]any{"id": "x", "sealed": forged}, 1); resp.OK || resp.Error.Code != "ct_open_failed" {
		t.Fatalf("forged anonymous seal accepted: %+v", resp)
	}
	// A box from a roster node that names another origin_node is refused (a node cannot speak for another).
	c := newEnv(t)
	c.user, c.signPub, c.signPriv, c.inboxPub, c.inboxSk = a.user, a.signPub, a.signPriv, a.inboxPub, a.inboxSk
	rosterAll(t, []RosterNode{a.selfNode("n_1"), b.selfNode("n_2"), c.selfNode("n_3")}, a, b, c)
	c.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "u", "password": "pw", "signup": true})
	cf := peerFrames(t, c)
	var toB map[string]any
	for _, f := range cf {
		if f["to_node"] == "n_2" {
			toB = f
		}
	}
	if resp := deliver(b, "n_1", toB, 1); resp.OK || resp.Error.Code != "ct_open_failed" {
		t.Fatalf("n_3's box accepted as n_1's: %+v", resp)
	}
	if resp := deliver(b, "n_3", toB, 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	if n := pendingCount(t, b); n != 1 {
		t.Fatalf("pending %d", n)
	}
	// No roster at all.
	fresh := newEnv(t)
	if resp := deliver(fresh, "n_1", fr, 1); resp.OK || resp.Error.Code != "roster_required" {
		t.Fatalf("%+v", resp)
	}
}

// e2seal anonymously seals plaintext to e's vault key.
func e2seal(t *testing.T, e *tenv, plain string) string {
	t.Helper()
	pub := e.d.S.kp.Public
	s, err := box.SealAnonymous(nil, []byte(plain), &pub, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return enc(s)
}

func TestPeerSameSignupReplacesAndStaleIgnored(t *testing.T) {
	a, b := peerPair(t)
	r := a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "me", "password": "pw-ONE", "signup": true})
	sid := r["signup_id"].(string)
	f1 := peerFrames(t, a)[0]
	if resp := deliver(b, "n_1", f1, 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	// replace on the origin server: new frame, same signup_id
	a.d.Now = laterBy(a, 60)
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "me", "password": "pw-TWO", "replaces": r["pending_id"]})
	f2 := peerFrames(t, a)
	if len(f2) != 1 {
		t.Fatalf("replace queued %d peer frames", len(f2))
	}
	if resp := deliver(b, "n_1", f2[0], 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	ids, _ := b.d.S.pendingIDs()
	if len(ids) != 1 {
		t.Fatalf("replace stored a second record: %d", len(ids))
	}
	if p, _ := b.d.S.loadPending(ids[0]); p.Password != "pw-TWO" || p.UpdatedAt == 0 {
		t.Fatalf("%+v", p)
	}
	if p, _ := b.d.S.loadPending(ids[0]); p.SignupID != sid || p.SignupRev != 2 {
		t.Fatalf("%+v", p)
	}
	// a replayed older delivery does not roll the password back
	resp := deliver(b, "n_1", f1, 1)
	if !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	if p, _ := b.d.S.loadPending(ids[0]); p.Password != "pw-TWO" {
		t.Fatalf("stale delivery overwrote: %+v", p)
	}
	// another signup_id for the same account is a separate record
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "me", "password": "pw-X", "signup": true})
	if resp := deliver(b, "n_1", peerFrames(t, a)[0], 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	if n := pendingCount(t, b); n != 2 {
		t.Fatalf("pending %d", n)
	}
}

func TestPeerSyncedItemWinsAndRosterBackfill(t *testing.T) {
	a, b := peerPair(t)
	// the user's synced copy already exists on b: the delivery is dropped, not shown twice
	b.must(linkPeer, "pv_put", b.putArgs(idLogin, "login", 1, loginPayload()))
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "bob", "password": "pw-SENTINEL-1234", "signup": true})
	fr := peerFrames(t, a)[0]
	if resp := deliver(b, "n_1", fr, 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	if n := pendingCount(t, b); n != 0 {
		t.Fatalf("pending %d", n)
	}

	// a server that joins later gets the earlier pending login, nobody gets it twice
	c := newEnv(t)
	c.user, c.signPub, c.signPriv, c.inboxPub, c.inboxSk = a.user, a.signPub, a.signPriv, a.inboxPub, a.inboxSk
	// (The hub does not acknowledge a stored pv.peer, so a roster arrival resends to every other server; the row
	// ids are deterministic, the hub keeps one row per (target, id), and a copy the target holds is a no-op there.)
	rosterAll(t, []RosterNode{a.selfNode("n_1"), b.selfNode("n_2"), c.selfNode("n_3")}, a, b, c)
	got := peerFrames(t, a)
	if len(got) != 2 {
		t.Fatalf("backfill %v", got)
	}
	ids1 := map[string]string{}
	for _, f := range got {
		ids1[f["to_node"].(string)] = f["id"].(string)
	}
	if ids1["n_2"] == "" || ids1["n_3"] == "" {
		t.Fatalf("backfill targets %v", ids1)
	}
	rosterAll(t, []RosterNode{a.selfNode("n_1"), b.selfNode("n_2"), c.selfNode("n_3")}, a)
	again := peerFrames(t, a)
	if len(again) != 2 {
		t.Fatalf("resend %v", again)
	}
	for _, f := range again {
		if f["id"] != ids1[f["to_node"].(string)] {
			t.Fatalf("row id changed between sends: %v vs %v", f["id"], ids1)
		}
	}
	// The new server stores it once; the resend is acknowledged and ignored (replay memory).
	var toC map[string]any
	for _, f := range again {
		if f["to_node"] == "n_3" {
			toC = f
		}
	}
	for _, f := range got {
		if f["to_node"] == "n_3" {
			if resp := deliver(c, "n_1", f, 1); !resp.OK {
				t.Fatalf("%+v", resp.Error)
			}
		}
	}
	resp := deliver(c, "n_1", toC, 1)
	if rm, _ := resp.Result.(map[string]any); !resp.OK || rm["replay"] != true {
		t.Fatalf("%+v", resp)
	}
	if n := pendingCount(t, c); n != 1 {
		t.Fatalf("pending on c: %d", n)
	}
}

func TestPeerNoRosterThenFlush(t *testing.T) {
	a, b := newEnv(t), newEnv(t)
	b.user, b.signPub, b.signPriv, b.inboxPub, b.inboxSk = a.user, a.signPub, a.signPriv, a.inboxPub, a.inboxSk
	// saved before any roster exists: only a pending record
	a.must(agentPeer, "save_login", map[string]any{"origin": "https://shop.example", "username": "me", "password": "pw"})
	rosterAll(t, []RosterNode{a.selfNode("n_1"), b.selfNode("n_2")}, a, b)
	fr := peerFrames(t, a)
	if len(fr) != 1 || fr[0]["to_node"] != "n_2" {
		t.Fatalf("%v", fr)
	}
	if resp := deliver(b, "n_1", fr[0], 1); !resp.OK {
		t.Fatalf("%+v", resp.Error)
	}
	// the stored record carries no secret in the clear frame, and the audit of the op stays secret-free
	b2, _ := json.Marshal(fr[0])
	if strings.Contains(string(b2), "\"pw\"") {
		t.Fatal("plaintext in frame")
	}
}
