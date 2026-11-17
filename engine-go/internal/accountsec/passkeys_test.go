package accountsec_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/synus/hub/internal/accountsec"
	"github.com/synus/hub/internal/accountsec/softauth"
)

const (
	origin = "https://hub.example.com"
	rpID   = "hub.example.com"
)

func registerPasskey(t *testing.T, k *kit) *softauth.Authenticator {
	t.Helper()
	k.svc.Now = time.Now // go-webauthn compares session expiry with the real clock
	ctx := context.Background()
	opts, err := k.svc.PasskeyBegin(ctx, k.uid, "u@example.com", origin)
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		Extensions map[string]any `json:"extensions"`
		RP         struct{ ID string }
	}
	if err := json.Unmarshal(opts, &o); err != nil {
		t.Fatal(err)
	}
	if _, ok := o.Extensions["prf"]; !ok || o.RP.ID != rpID {
		t.Fatalf("options %s", opts)
	}
	au := softauth.New()
	cred, err := au.Register(opts, origin, rpID)
	if err != nil {
		t.Fatal(err)
	}
	id, err := k.svc.PasskeyFinish(ctx, k.uid, "u@example.com", origin, "Laptop", cred, true)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if id != au.CredIDB64() {
		t.Fatalf("stored id %q != credential id %q", id, au.CredIDB64())
	}
	return au
}

func TestPasskeyRegistrationStoresCredential(t *testing.T) {
	k := newKit(t)
	au := registerPasskey(t, k)
	pks, _ := k.st.ASListPasskeys(context.Background(), k.uid)
	if len(pks) != 1 || pks[0].ID != au.CredIDB64() || pks[0].Name != "Laptop" || !pks[0].PRF || len(pks[0].PublicKey) == 0 {
		t.Fatalf("%+v", pks)
	}
	sum, _ := k.svc.Summarize(context.Background(), k.uid, "u@example.com")
	if sum.Passkeys != 1 {
		t.Fatalf("summary %+v", sum)
	}
}

func TestPasskeyRegistrationRejectsReplayAndWrongOrigin(t *testing.T) {
	k := newKit(t)
	k.svc.Now = time.Now
	ctx := context.Background()
	opts, _ := k.svc.PasskeyBegin(ctx, k.uid, "u@example.com", origin)
	au := softauth.New()
	// Created for another origin: refused.
	evil, _ := au.Register(opts, "https://evil.example", rpID)
	if _, err := k.svc.PasskeyFinish(ctx, k.uid, "u@example.com", origin, "x", evil, false); !errors.Is(err, accountsec.ErrPasskeyInvalid) {
		t.Fatalf("wrong origin: %v", err)
	}
	// The ceremony is single use: the failed attempt consumed it; a good credential now has no ceremony.
	good, _ := au.Register(opts, origin, rpID)
	if _, err := k.svc.PasskeyFinish(ctx, k.uid, "u@example.com", origin, "x", good, false); !errors.Is(err, accountsec.ErrPasskeyInvalid) {
		t.Fatalf("reuse of a consumed ceremony: %v", err)
	}
	// A challenge answered for a different ceremony is refused.
	opts1, _ := k.svc.PasskeyBegin(ctx, k.uid, "u@example.com", origin)
	opts2, _ := k.svc.PasskeyBegin(ctx, k.uid, "u@example.com", origin)
	stale, _ := au.Register(opts1, origin, rpID)
	if _, err := k.svc.PasskeyFinish(ctx, k.uid, "u@example.com", origin, "x", stale, false); !errors.Is(err, accountsec.ErrPasskeyInvalid) {
		t.Fatalf("stale ceremony: %v", err)
	}
	_ = opts2
	if pks, _ := k.st.ASListPasskeys(ctx, k.uid); len(pks) != 0 {
		t.Fatalf("a rejected credential was stored: %+v", pks)
	}
}

func TestPasskeyAssertionForStrictHandshake(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	au := registerPasskey(t, k)
	challenge := sha256.Sum256([]byte(`{"canonical":"challenge"}`))
	optsJSON, err := k.svc.AssertionOptions(ctx, k.uid, origin, challenge[:])
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		Challenge        string `json:"challenge"`
		UserVerification string `json:"userVerification"`
		AllowCredentials []struct {
			ID string `json:"id"`
		} `json:"allowCredentials"`
	}
	if err := json.Unmarshal(optsJSON, &o); err != nil {
		t.Fatal(err)
	}
	if o.Challenge != base64.RawURLEncoding.EncodeToString(challenge[:]) || len(o.AllowCredentials) != 1 || o.AllowCredentials[0].ID != au.CredIDB64() {
		t.Fatalf("assertion options %s", optsJSON)
	}
	if o.UserVerification != "required" {
		t.Fatalf("strict handshake must require user verification, got %q", o.UserVerification)
	}
	good, _ := au.Assert(o.Challenge, origin, rpID)
	if err := k.svc.VerifyAssertion(ctx, k.uid, origin, challenge[:], good); err != nil {
		t.Fatalf("valid assertion: %v", err)
	}
	pks, _ := k.st.ASListPasskeys(ctx, k.uid)
	if pks[0].SignCount != 1 || pks[0].LastUsedAt == 0 {
		t.Fatalf("sign counter not recorded: %+v", pks[0])
	}
	// Assertions that must fail: wrong challenge, wrong origin, another key, garbage.
	other := sha256.Sum256([]byte("another challenge"))
	wrongChallenge, _ := au.Assert(base64.RawURLEncoding.EncodeToString(other[:]), origin, rpID)
	wrongOrigin, _ := au.Assert(o.Challenge, "https://evil.example", rpID)
	wrongRP, _ := au.Assert(o.Challenge, origin, "evil.example")
	stranger := softauth.New()
	stranger.UserHandle = au.UserHandle
	byStranger, _ := stranger.Assert(o.Challenge, origin, rpID)
	// Same credential id but a different private key.
	forged := softauth.New()
	forged.CredID, forged.UserHandle = au.CredID, au.UserHandle
	byForger, _ := forged.Assert(o.Challenge, origin, rpID)
	for name, a := range map[string]json.RawMessage{
		"wrong challenge": wrongChallenge, "wrong origin": wrongOrigin, "wrong rp": wrongRP,
		"unregistered credential": byStranger, "forged signature": byForger, "garbage": json.RawMessage(`{"id":"x"}`), "empty": nil,
	} {
		if err := k.svc.VerifyAssertion(ctx, k.uid, origin, challenge[:], a); !errors.Is(err, accountsec.ErrPasskeyInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A user with no passkeys cannot satisfy strict mode at all.
	k2 := newKit(t)
	if _, err := k2.svc.AssertionOptions(ctx, k2.uid, origin, challenge[:]); err == nil {
		t.Error("assertion options for a user without passkeys")
	}
}

func TestPasskeyAssertionRejectsCounterRegression(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	au := registerPasskey(t, k)
	challenge := sha256.Sum256([]byte(`{"canonical":"clone"}`))
	b64 := base64.RawURLEncoding.EncodeToString(challenge[:])
	for i := 0; i < 2; i++ {
		a, _ := au.Assert(b64, origin, rpID)
		if err := k.svc.VerifyAssertion(ctx, k.uid, origin, challenge[:], a); err != nil {
			t.Fatalf("assertion %d: %v", i, err)
		}
	}
	// A clone starts again from a lower counter: strict mode must refuse it.
	au.SignCount = 0
	cloned, _ := au.Assert(b64, origin, rpID)
	if err := k.svc.VerifyAssertion(ctx, k.uid, origin, challenge[:], cloned); !errors.Is(err, accountsec.ErrPasskeyInvalid) {
		t.Fatalf("counter regression accepted: %v", err)
	}
	pks, _ := k.st.ASListPasskeys(ctx, k.uid)
	if pks[0].SignCount != 2 {
		t.Fatalf("stored counter moved after a clone warning: %d", pks[0].SignCount)
	}
}
