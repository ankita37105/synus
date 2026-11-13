package pvault_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/httpapi/accountstore"
	"github.com/synus/hub/internal/pvault"
	"github.com/synus/hub/internal/store"
)

const testOrigin = "https://hub.example.com"

type env struct {
	t     *testing.T
	ctx   context.Context
	st    contracts.PVaultStore
	acct  accountstore.Store
	uid   string
	sid   string
	svc   *pvault.Service
	dev   *ecdsa.PrivateKey
	devID string
	now   time.Time
	mu    sync.Mutex
	hard  []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	cs, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	ctx := context.Background()
	u, err := cs.CreateUser(ctx, "u@example.com", "U", "hash")
	if err != nil {
		t.Fatal(err)
	}
	pv, err := cs.(contracts.PVaultProvider).PVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctx: ctx, st: pv, acct: cs.(accountstore.Store), uid: u.ID, now: time.Unix(1_760_000_000, 0)}
	e.sid = e.newSession()
	e.svc = &pvault.Service{St: pv, Now: func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now },
		OnHardFail: func(_ context.Context, uid, reason string) {
			e.mu.Lock()
			e.hard = append(e.hard, reason)
			e.mu.Unlock()
		}}
	e.dev, e.devID = e.addDevice()
	signPub, _, _ := ed25519.GenerateKey(rand.Reader)
	inbox := make([]byte, 32)
	rand.Read(inbox)
	wrapped := make([]byte, 73)
	wrapped[0] = 1
	err = pv.PVSetupVault(ctx, contracts.PVSetup{
		State:   contracts.PVState{UserID: u.ID, SignPub: pvault.B64.EncodeToString(signPub), InboxPub: pvault.B64.EncodeToString(inbox), CreatedAt: e.now.Unix()},
		Device:  contracts.PVDevice{ID: e.devID, Name: "test", PubSPKI: spkiB64(&e.dev.PublicKey)},
		Keywrap: contracts.PVKeywrap{ID: pvault.RandomID(), Kind: "passphrase", Params: "{}", WrappedUVK: pvault.B64.EncodeToString(wrapped), CreatedAt: e.now.Unix()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func spkiB64(pub *ecdsa.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		panic(err)
	}
	return pvault.B64.EncodeToString(der)
}

func (e *env) newSession() string {
	id := pvault.RandomID() + pvault.RandomID() // 44 chars
	if err := e.acct.CreateSession(e.ctx, accountstore.Session{ID: id, UserID: e.uid, CreatedAt: e.now, LastSeen: e.now}, 50, e.now.Add(-time.Hour)); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// addDevice registers a second ECDSA key as a device (setup registers the first
// through the returned values, so this is also used for extra devices).
func (e *env) addDevice() (*ecdsa.PrivateKey, string) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return k, pvault.RandomID()
}

func sign(k *ecdsa.PrivateKey, msg string) string {
	h := sha256.Sum256([]byte(msg))
	r, s, _ := ecdsa.Sign(rand.Reader, k, h[:])
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	s.FillBytes(raw[32:])
	return pvault.B64.EncodeToString(raw)
}

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }

func (e *env) begin() pvault.BeginResult {
	e.t.Helper()
	res, err := e.svc.Begin(e.ctx, e.uid, e.sid, e.devID, testOrigin)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) in(res pvault.BeginResult, sig string) pvault.CompleteIn {
	return pvault.CompleteIn{UserID: e.uid, SessionID: e.sid, RequestOrigin: testOrigin, HandshakeID: res.HandshakeID, DeviceID: e.devID, Sig: sig}
}

func (e *env) wantHard(err error, reason string) {
	e.t.Helper()
	var h *pvault.HardFailure
	if !errors.As(err, &h) || h.Reason != reason {
		e.t.Fatalf("want hard failure %q, got %v", reason, err)
	}
	st, gerr := e.st.PVGetState(e.ctx, e.uid)
	if gerr != nil {
		e.t.Fatal(gerr)
	}
	if st.LockState != contracts.PVLockReverify || st.LockReason != reason {
		e.t.Fatalf("state after hard failure: %+v", st)
	}
	if _, oerr := e.st.PVGetOpen(e.ctx, e.sid); !errors.Is(oerr, contracts.ErrNotFound) {
		e.t.Fatalf("open row survived a lockout: %v", oerr)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.hard) != 1 || e.hard[0] != reason {
		e.t.Fatalf("OnHardFail calls = %v", e.hard)
	}
}

func TestHandshakeOpensVaultForTenMinutes(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	// The challenge is canonical JSON with the documented fields.
	var ch map[string]any
	if err := json.Unmarshal([]byte(res.Challenge), &ch); err != nil {
		t.Fatal(err)
	}
	canon, _ := pvault.CanonicalizeJSON([]byte(res.Challenge))
	if string(canon) != res.Challenge {
		t.Fatalf("challenge is not canonical:\n%s\n%s", canon, res.Challenge)
	}
	for k, want := range map[string]any{"device_id": e.devID, "origin": testOrigin, "user_id": e.uid, "v": float64(1), "sid": pvault.SessionHash(e.sid), "hid": res.HandshakeID} {
		if ch[k] != want {
			t.Errorf("challenge[%s] = %v, want %v", k, ch[k], want)
		}
	}
	if ch["exp"].(float64)-ch["iat"].(float64) != 30 {
		t.Errorf("exp-iat = %v", ch["exp"].(float64)-ch["iat"].(float64))
	}
	out, err := e.svc.Complete(e.ctx, e.in(res, sign(e.dev, res.Challenge)))
	if err != nil {
		t.Fatal(err)
	}
	if out.OpenUntil != e.now.Unix()+600 || out.DeviceID != e.devID {
		t.Fatalf("out = %+v", out)
	}
	o, err := e.st.PVGetOpen(e.ctx, e.sid)
	if err != nil || o.Scope != "open" || o.OpenUntil != out.OpenUntil {
		t.Fatalf("open row %+v %v", o, err)
	}
	dev, _ := e.st.PVGetDevice(e.ctx, e.uid, e.devID)
	if dev.LastUsedAt != e.now.Unix() {
		t.Errorf("last_used_at = %d", dev.LastUsedAt)
	}
}

func TestHandshakeForgedSignatureLocksVault(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	_, err := e.svc.Complete(e.ctx, e.in(res, sign(other, res.Challenge)))
	e.wantHard(err, pvault.ReasonBadSignature)
}

func TestHandshakeSignatureOverOtherBytesIsForged(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	_, err := e.svc.Complete(e.ctx, e.in(res, sign(e.dev, res.Challenge+" ")))
	e.wantHard(err, pvault.ReasonBadSignature)
}

func TestHandshakeRejectsDERAndShortSignatures(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	h := sha256.Sum256([]byte(res.Challenge))
	der, _ := ecdsa.SignASN1(rand.Reader, e.dev, h[:])
	_, err := e.svc.Complete(e.ctx, e.in(res, pvault.B64.EncodeToString(der)))
	e.wantHard(err, pvault.ReasonBadSignature)
}

func TestHandshakeWrongSessionLocksVault(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	other := e.newSession()
	in := e.in(res, sign(e.dev, res.Challenge))
	in.SessionID = other
	_, err := e.svc.Complete(e.ctx, in)
	e.sid = other
	e.wantHard(err, pvault.ReasonSessionMismatch)
}

func TestHandshakeWrongOrigin(t *testing.T) {
	e := newEnv(t)
	for _, origin := range []string{"https://evil.example", "", "http://hub.example.com"} {
		res := e.begin()
		in := e.in(res, sign(e.dev, res.Challenge))
		in.RequestOrigin = origin
		_, err := e.svc.Complete(e.ctx, in)
		var h *pvault.HardFailure
		if !errors.As(err, &h) || h.Reason != pvault.ReasonOriginMismatch {
			t.Fatalf("origin %q: %v", origin, err)
		}
		// Unlock for the next round.
		if err := e.st.PVUnlockVault(e.ctx, e.uid, e.now.Unix()); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		e.hard = nil
		e.mu.Unlock()
	}
}

func TestHandshakeWrongDeviceLocksVault(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	in := e.in(res, sign(e.dev, res.Challenge))
	in.DeviceID = pvault.RandomID()
	_, err := e.svc.Complete(e.ctx, in)
	e.wantHard(err, pvault.ReasonDeviceMismatch)
}

func TestHandshakeRevokedDeviceCannotComplete(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	if err := e.st.PVRevokeDevice(e.ctx, e.uid, e.devID, e.now.Unix()); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.Complete(e.ctx, e.in(res, sign(e.dev, res.Challenge)))
	e.wantHard(err, pvault.ReasonDeviceMismatch)
	// And begin refuses a revoked device softly.
	e2, _ := e.svc.Begin(e.ctx, e.uid, e.sid, e.devID, testOrigin)
	if e2.HandshakeID != "" {
		t.Fatal("begin for a revoked device succeeded")
	}
}

func TestHandshakeExpiredIsSoft(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	e.advance(31 * time.Second)
	_, err := e.svc.Complete(e.ctx, e.in(res, sign(e.dev, res.Challenge)))
	if !errors.Is(err, pvault.ErrHandshakeExpired) {
		t.Fatalf("got %v", err)
	}
	st, _ := e.st.PVGetState(e.ctx, e.uid)
	if st.LockState != contracts.PVLockOK {
		t.Fatal("a soft failure locked the vault")
	}
	// Still valid at exactly 30 s.
	e2 := newEnv(t)
	r2 := e2.begin()
	e2.advance(30 * time.Second)
	if _, err := e2.svc.Complete(e2.ctx, e2.in(r2, sign(e2.dev, r2.Challenge))); err != nil {
		t.Fatalf("30 s should still pass: %v", err)
	}
}

func TestHandshakeUnknownIDIsSoft(t *testing.T) {
	e := newEnv(t)
	in := pvault.CompleteIn{UserID: e.uid, SessionID: e.sid, RequestOrigin: testOrigin, HandshakeID: pvault.RandomID(), DeviceID: e.devID, Sig: "AAAA"}
	if _, err := e.svc.Complete(e.ctx, in); !errors.Is(err, pvault.ErrHandshakeUnknown) {
		t.Fatalf("got %v", err)
	}
	st, _ := e.st.PVGetState(e.ctx, e.uid)
	if st.LockState != contracts.PVLockOK {
		t.Fatal("unknown handshake locked the vault")
	}
}

func TestHandshakeIdempotentRetryThenReplayLocks(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	sig := sign(e.dev, res.Challenge)
	first, err := e.svc.Complete(e.ctx, e.in(res, sig))
	if err != nil {
		t.Fatal(err)
	}
	e.advance(3 * time.Second) // double tap
	again, err := e.svc.Complete(e.ctx, e.in(res, sig))
	if err != nil {
		t.Fatalf("retry within the grace window must succeed: %v", err)
	}
	if again.OpenUntil != first.OpenUntil {
		t.Fatalf("retry opened a new window: %d vs %d", again.OpenUntil, first.OpenUntil)
	}
	st, _ := e.st.PVGetState(e.ctx, e.uid)
	if st.LockState != contracts.PVLockOK {
		t.Fatal("idempotent retry locked the vault")
	}
	// Past the grace window the same request is a replay.
	e.advance(10 * time.Second)
	_, err = e.svc.Complete(e.ctx, e.in(res, sig))
	e.wantHard(err, pvault.ReasonReplay)
}

func TestHandshakeReplayWithDifferentSignatureLocks(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	if _, err := e.svc.Complete(e.ctx, e.in(res, sign(e.dev, res.Challenge))); err != nil {
		t.Fatal(err)
	}
	// ECDSA signatures are randomised: a second valid signature differs.
	_, err := e.svc.Complete(e.ctx, e.in(res, sign(e.dev, res.Challenge)))
	e.wantHard(err, pvault.ReasonReplay)
}

func TestHandshakeSingleUseUnderConcurrency(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	sig := sign(e.dev, res.Challenge)
	var wg sync.WaitGroup
	oks := make(chan int64, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if out, err := e.svc.Complete(e.ctx, e.in(res, sig)); err == nil {
				oks <- out.OpenUntil
			}
		}()
	}
	wg.Wait()
	close(oks)
	var first int64
	n := 0
	for v := range oks {
		if first == 0 {
			first = v
		}
		if v != first {
			t.Fatalf("two different open windows: %d %d", first, v)
		}
		n++
	}
	if n == 0 {
		t.Fatal("nobody succeeded")
	}
	h, _ := e.st.PVGetHandshake(e.ctx, e.uid, res.HandshakeID)
	if !h.Used {
		t.Fatal("handshake was not marked used")
	}
}

func TestHandshakeStrictModeNeedsPasskey(t *testing.T) {
	e := newEnv(t)
	if err := e.st.PVSetStrict(e.ctx, e.uid, true, e.now.Unix()); err != nil {
		t.Fatal(err)
	}
	res := e.begin()
	in := e.in(res, sign(e.dev, res.Challenge))
	_, err := e.svc.Complete(e.ctx, in)
	e.wantHard(err, pvault.ReasonPasskeyFailed)

	// With a verifier that accepts the challenge hash it passes, and receives SHA-256 of the challenge.
	e2 := newEnv(t)
	_ = e2.st.PVSetStrict(e2.ctx, e2.uid, true, e2.now.Unix())
	r2 := e2.begin()
	in2 := e2.in(r2, sign(e2.dev, r2.Challenge))
	want := sha256.Sum256([]byte(r2.Challenge))
	in2.VerifyPasskey = func(h []byte) error {
		if string(h) != string(want[:]) {
			return errors.New("wrong challenge hash")
		}
		return nil
	}
	if _, err := e2.svc.Complete(e2.ctx, in2); err != nil {
		t.Fatal(err)
	}
}

func TestLockedVaultRefusesHandshake(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	if err := e.st.PVLockVault(e.ctx, e.uid, "bad_signature", e.now.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Complete(e.ctx, e.in(res, sign(e.dev, res.Challenge))); !errors.Is(err, pvault.ErrLocked) {
		t.Fatalf("got %v", err)
	}
}

func TestOtherUsersHandshakeIsUnknown(t *testing.T) {
	e := newEnv(t)
	res := e.begin()
	in := e.in(res, sign(e.dev, res.Challenge))
	in.UserID = "someone-else"
	if _, err := e.svc.Complete(e.ctx, in); err == nil {
		t.Fatal("completed another user's handshake")
	}
}
