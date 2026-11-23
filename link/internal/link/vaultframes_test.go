package link

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/nacl/box"

	"github.com/synus/link/internal/vaultd"
)

var rb = base64.RawURLEncoding

type pvRig struct {
	h        *Handler
	s        *capSender
	srvPath  string
	identity struct{ VaultPub, FP string }
	signPub  ed25519.PublicKey
	signPriv ed25519.PrivateKey
	inboxPub *[32]byte
	vaultPub [32]byte
}

func newPVRig(t *testing.T) *pvRig {
	t.Helper()
	vaultd.SetTrustConfirmRequired(false) // first-use confirmation is covered in the vaultd package
	st, err := vaultd.OpenStore(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	d := vaultd.NewWithStore(vaultd.Config{AgentUID: 1000, LinkUID: 1001}, st)
	dir, _ := shortTempDir(t)
	path := filepath.Join(dir, "v.sock")
	srv := &vaultd.Server{D: d, Path: path, PeerFn: func(net.Conn) (vaultd.Peer, error) { return vaultd.Peer{UID: 1001, PID: 1}, nil }}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = srv.Serve(ctx) }()
	t.Cleanup(func() { cancel(); _ = srv.Close() })
	t.Setenv("SYNUS_VAULT_SOCK", path)

	h, s := diagHandler()
	r := &pvRig{h: h, s: s, srvPath: path}
	r.signPub, r.signPriv, _ = ed25519.GenerateKey(rand.Reader)
	r.inboxPub, _, _ = box.GenerateKey(rand.Reader)
	var id struct {
		VaultPub string `json:"vault_pub"`
		FP       string `json:"fp"`
	}
	if err := vaultd.DefaultClient().Do(context.Background(), "identity", map[string]any{}, &id); err != nil {
		t.Fatal(err)
	}
	pub, _ := rb.DecodeString(id.VaultPub)
	copy(r.vaultPub[:], pub)
	r.identity.VaultPub, r.identity.FP = id.VaultPub, id.FP
	return r
}

// frame dispatches a hub frame, waits for its pv.ack and returns it.
func (r *pvRig) frame(t *testing.T, typ string, data any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(data)
	id := fmt.Sprintf("f-%d", time.Now().UnixNano())
	before := len(r.s.frames)
	r.h.Dispatch(Frame{ID: id, Type: typ, Data: raw})
	dl := time.Now().Add(5 * time.Second)
	for time.Now().Before(dl) {
		r.s.mu.Lock()
		for _, f := range r.s.frames[before:] {
			if f["_type"] == TypePVAck && f["ref_id"] == id {
				r.s.mu.Unlock()
				return f
			}
		}
		r.s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no pv.ack for %s", typ)
	return nil
}

func (r *pvRig) roster(ts int) map[string]any {
	canon := fmt.Sprintf(`{"inbox_pub":%q,"nodes":[{"fp":%q,"id":"n_1","pub_b64":%q}],"ts":%d,"user_id":"u_1","v":1}`,
		rb.EncodeToString(r.inboxPub[:]), r.identity.FP, r.identity.VaultPub, ts)
	sig := ed25519.Sign(r.signPriv, append([]byte("pv1|roster|"), canon...))
	return map[string]any{"roster": canon, "sig": rb.EncodeToString(sig), "sign_pub": rb.EncodeToString(r.signPub)}
}

func (r *pvRig) put(id string, version int, tamper bool) map[string]any {
	ik := make([]byte, 32)
	_, _ = rand.Read(ik)
	pt, _ := json.Marshal(map[string]any{"v": 1, "label": "Shop API", "name": "SHOP_KEY", "value": "v", "allowed_hosts": []string{"api.shop.example"}})
	padded := make([]byte, 256)
	copy(padded, pt)
	padded[len(pt)] = 0x80
	aead, _ := chacha20poly1305.NewX(ik)
	nonce := make([]byte, 24)
	_, _ = rand.Read(nonce)
	aad := fmt.Sprintf("pv1|item|u_1|%s|env|%d", id, version)
	ct := append(append([]byte{1}, nonce...), aead.Seal(nil, nonce, padded, []byte(aad))...)
	if tamper {
		ct[len(ct)-1] ^= 1
	}
	sealed, _ := box.SealAnonymous(nil, ik, &r.vaultPub, rand.Reader)
	return map[string]any{"user_id": "u_1", "item_id": id, "version": version, "type": "env",
		"ct": rb.EncodeToString(ct), "sealed_ik": rb.EncodeToString(sealed)}
}

func TestPVFramesWiring(t *testing.T) {
	r := newPVRig(t)
	const itemID = "AAAAAAAAAAAAAAAAAAAAAA"

	if caps := pvCaps(); len(caps) != 1 || caps[0] != CapPVault {
		t.Fatalf("caps %v", caps)
	}
	// Without a roster a put is refused with the spec'd code.
	if a := r.frame(t, TypePVPut, r.put(itemID, 1, false)); a["ok"] != false || a["code"] != "roster_required" {
		t.Fatalf("%v", a)
	}
	if a := r.frame(t, TypePVRoster, r.roster(10)); a["ok"] != true {
		t.Fatalf("roster: %v", a)
	}
	if a := r.frame(t, TypePVRoster, r.roster(10)); a["ok"] != false || a["code"] != "roster_rollback" {
		t.Fatalf("rollback: %v", a)
	}
	// pv.inbox_pub is only a convenience copy: acked, no effect.
	if a := r.frame(t, TypePVInboxPub, map[string]any{"inbox_pub": "x"}); a["ok"] != true {
		t.Fatalf("%v", a)
	}
	if a := r.frame(t, TypePVPut, r.put(itemID, 1, true)); a["ok"] != false || a["code"] != "ct_open_failed" {
		t.Fatalf("tampered: %v", a)
	}
	a := r.frame(t, TypePVPut, r.put(itemID, 1, false))
	if a["ok"] != true || a["item_id"] != itemID || a["version"].(float64) != 1 {
		t.Fatalf("put: %v", a)
	}
	if a := r.frame(t, TypePVPut, r.put(itemID, 1, false)); a["ok"] != false || a["code"] != "version_stale" {
		t.Fatalf("same version, new ct: %v", a)
	}
	if a := r.frame(t, "pv.bogus", map[string]any{}); a["ok"] != false || a["code"] != "bad_request" {
		t.Fatalf("%v", a)
	}

	// hello + state announce the vault key and the stored versions.
	r.s.mu.Lock()
	r.s.frames = nil
	r.s.mu.Unlock()
	if !r.h.pvHello() {
		t.Fatal("hello failed")
	}
	hello, state := r.s.frames[0], r.s.frames[1]
	if hello["_type"] != TypePVHello || hello["vault_pub"] != r.identity.VaultPub || hello["fp"] != r.identity.FP || hello["roster_ts"].(float64) != 10 {
		t.Fatalf("%v", hello)
	}
	items := state["items"].([]any)
	if state["_type"] != TypePVState || len(items) != 1 || items[0].(map[string]any)["version"].(float64) != 1 {
		t.Fatalf("%v", state)
	}

	// Outbox: a recovery step queues pv.recover_result; the link sends it and acks vaultd.
	pin, _ := json.Marshal(map[string]string{"pin": "1234567890"})
	sealed, _ := box.SealAnonymous(nil, pin, &r.vaultPub, rand.Reader)
	ts := time.Now().Unix()
	sum := sha256.Sum256(sealed)
	sig := ed25519.Sign(r.signPriv, []byte(fmt.Sprintf("pv1|recover|set_pin|recpin1|%x|%d", sum, ts)))
	if a := r.frame(t, TypePVRecover, map[string]any{"action": "set_pin", "recovery_id": "recpin1", "sealed_request": rb.EncodeToString(sealed), "ts": ts, "sig": rb.EncodeToString(sig)}); a["ok"] != true {
		t.Fatalf("%v", a)
	}
	r.s.mu.Lock()
	r.s.frames = nil
	r.s.mu.Unlock()
	if !r.h.pvDrain() {
		t.Fatal("drain failed")
	}
	if len(r.s.frames) != 1 || r.s.frames[0]["_type"] != TypePVRecoverResult || r.s.frames[0]["status"] != "ready" {
		t.Fatalf("%v", r.s.frames)
	}
	r.s.frames = nil
	if !r.h.pvDrain() || len(r.s.frames) != 0 {
		t.Fatalf("outbox not acked: %v", r.s.frames)
	}

	// Delete.
	if a := r.frame(t, TypePVDelete, map[string]any{"user_id": "u_1", "item_id": itemID, "version": 1}); a["ok"] != true {
		t.Fatalf("%v", a)
	}
}

func TestPVFramesWithoutVaultd(t *testing.T) {
	t.Setenv("SYNUS_VAULT_SOCK", filepath.Join(t.TempDir(), "none.sock"))
	t.Setenv("SYNUS_VAULTD_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	if caps := pvCaps(); len(caps) != 0 {
		t.Fatalf("older install must not announce pvault: %v", caps)
	}
	h, s := diagHandler()
	h.pvOnConnected() // must be a no-op: no poller, no frames
	if len(s.frames) != 0 {
		t.Fatal("frames sent without vaultd")
	}
	h.Dispatch(Frame{ID: "x1", Type: TypePVPut, Data: json.RawMessage(`{}`)})
	dl := time.Now().Add(3 * time.Second)
	for time.Now().Before(dl) {
		s.mu.Lock()
		n := len(s.frames)
		s.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a := s.last()
	if a["_type"] != TypePVAck || a["ok"] != false || a["code"] != "vaultd_unavailable" || a["ref_id"] != "x1" {
		t.Fatalf("%v", a)
	}
	if _, err := os.Stat(os.Getenv("SYNUS_VAULT_SOCK")); err == nil {
		t.Fatal("unexpected socket")
	}
}

func storeDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPVPeerFrameRelayedToVaultd(t *testing.T) {
	r := newPVRig(t)
	if a := r.frame(t, TypePVRoster, r.roster(10)); a["ok"] != true {
		t.Fatalf("roster: %v", a)
	}
	// Reaches vaultd (not "unknown pv frame"): a sender outside the roster is refused there.
	a := r.frame(t, TypePVPeer, map[string]any{"id": "AAAAAAAAAAAAAAAAAAAAAA", "from_node": "n_9", "created_at": 1, "sealed": rb.EncodeToString(make([]byte, 80))})
	if a["ok"] != false || a["code"] != "roster_mismatch" {
		t.Fatalf("%v", a)
	}
}
