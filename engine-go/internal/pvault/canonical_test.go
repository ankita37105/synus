package pvault_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/synus/hub/internal/pvault"
)

func TestCanonicalSortsKeysAndEscapesMinimally(t *testing.T) {
	got, err := pvault.Canonical(map[string]any{"b": 1, "a": map[string]any{"z": "x\"y\n\u0001é<>&", "y": []any{int64(2), true, nil}}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":{"y":[2,true,null],"z":"x\"y\n\u0001é<>&"},"b":1}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestCanonicalizeJSONRejectsNonIntegersAndDetectsFormatting(t *testing.T) {
	for _, bad := range []string{`{"a":1.5}`, `{"a":1e3}`, `{"a":1} x`, `[`} {
		if _, err := pvault.CanonicalizeJSON([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	c, err := pvault.CanonicalizeJSON([]byte(`{ "b": 2, "a": 1 }`))
	if err != nil || string(c) != `{"a":1,"b":2}` {
		t.Fatalf("%s %v", c, err)
	}
}

func TestStrictBase64(t *testing.T) {
	for _, bad := range []string{"AA==", "a+b/", "AAA=", "A"} {
		if _, err := pvault.DecodeB64(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := pvault.DecodeB64Len("AAAA", 3); err != nil {
		t.Fatal(err)
	}
}

func TestNormOrigin(t *testing.T) {
	cases := map[string]string{
		"https://Hub.Example.com":      "https://hub.example.com",
		"https://hub.example.com:443":  "https://hub.example.com",
		"http://localhost:80/":         "http://localhost",
		"http://localhost:8080":        "http://localhost:8080",
		"https://hub.example.com/path": "",
		"ftp://x":                      "",
		"hub.example.com":              "",
		"https://u@hub.example.com":    "",
	}
	for in, want := range cases {
		if got := pvault.NormOrigin(in); got != want {
			t.Errorf("NormOrigin(%q) = %q, want %q", in, got, want)
		}
	}
}

type rosterKit struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

func newRosterKit() rosterKit {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return rosterKit{pub, priv}
}

func (k rosterKit) sign(roster string) string {
	return pvault.B64.EncodeToString(ed25519.Sign(k.priv, append([]byte(pvault.RosterPrefix), roster...)))
}

func b32(n byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = n
	}
	return pvault.B64.EncodeToString(b)
}

func TestParseRoster(t *testing.T) {
	k := newRosterKit()
	signPub := pvault.B64.EncodeToString(k.pub)
	inbox := b32(7)
	mk := func(ts string) string {
		return `{"inbox_pub":"` + inbox + `","nodes":[{"fp":"AAAA-BBBB","id":"n_1","pub_b64":"` + b32(1) + `"},{"fp":"CCCC-DDDD","id":"n_2","pub_b64":"` + b32(2) + `"}],"ts":` + ts + `,"user_id":"u_1","v":1}`
	}
	good := mk("100")
	r, err := pvault.ParseRoster(good, k.sign(good), signPub, "u_1", inbox, 99)
	if err != nil || len(r.Nodes) != 2 || r.TS != 100 {
		t.Fatalf("good roster: %+v %v", r, err)
	}
	if _, err := pvault.ParseRoster(good, k.sign(good), signPub, "u_1", inbox, 100); !errors.Is(err, pvault.ErrRosterRollback) {
		t.Errorf("same ts: %v", err)
	}
	if _, err := pvault.ParseRoster(good, k.sign(good), signPub, "u_2", inbox, 0); !errors.Is(err, pvault.ErrRosterInvalid) {
		t.Errorf("other user: %v", err)
	}
	if _, err := pvault.ParseRoster(good, k.sign(good), signPub, "u_1", b32(8), 0); !errors.Is(err, pvault.ErrRosterInvalid) {
		t.Errorf("swapped inbox_pub: %v", err)
	}
	other := newRosterKit()
	if _, err := pvault.ParseRoster(good, other.sign(good), signPub, "u_1", inbox, 0); !errors.Is(err, pvault.ErrRosterSig) {
		t.Errorf("wrong key: %v", err)
	}
	tampered := mk("101")
	if _, err := pvault.ParseRoster(tampered, k.sign(good), signPub, "u_1", inbox, 0); !errors.Is(err, pvault.ErrRosterSig) {
		t.Errorf("tampered: %v", err)
	}
	spaced := `{ "inbox_pub":"` + inbox + `","nodes":[],"ts":5,"user_id":"u_1","v":1}`
	if _, err := pvault.ParseRoster(spaced, k.sign(spaced), signPub, "u_1", inbox, 0); !errors.Is(err, pvault.ErrRosterInvalid) {
		t.Errorf("non canonical: %v", err)
	}
	unsorted := `{"inbox_pub":"` + inbox + `","nodes":[{"fp":"C","id":"n_2","pub_b64":"` + b32(2) + `"},{"fp":"A","id":"n_1","pub_b64":"` + b32(1) + `"}],"ts":5,"user_id":"u_1","v":1}`
	if _, err := pvault.ParseRoster(unsorted, k.sign(unsorted), signPub, "u_1", inbox, 0); !errors.Is(err, pvault.ErrRosterInvalid) {
		t.Errorf("unsorted nodes: %v", err)
	}
	badKey := `{"inbox_pub":"` + inbox + `","nodes":[{"fp":"A","id":"n_1","pub_b64":"AAAA"}],"ts":5,"user_id":"u_1","v":1}`
	if _, err := pvault.ParseRoster(badKey, k.sign(badKey), signPub, "u_1", inbox, 0); !errors.Is(err, pvault.ErrRosterInvalid) {
		t.Errorf("short node key: %v", err)
	}
}

func TestVerifyStepup(t *testing.T) {
	k := newRosterKit()
	nonce := make([]byte, 32)
	rand.Read(nonce)
	sig := pvault.B64.EncodeToString(ed25519.Sign(k.priv, append([]byte(pvault.StepupPrefix), nonce...)))
	signPub := pvault.B64.EncodeToString(k.pub)
	if !pvault.VerifyStepup(signPub, nonce, sig) {
		t.Fatal("valid proof rejected")
	}
	nonce[0] ^= 1
	if pvault.VerifyStepup(signPub, nonce, sig) {
		t.Fatal("proof over another nonce accepted")
	}
	// A roster signature must not double as a step-up proof (domain separation).
	rs := pvault.B64.EncodeToString(ed25519.Sign(k.priv, append([]byte(pvault.RosterPrefix), nonce...)))
	if pvault.VerifyStepup(signPub, nonce, rs) {
		t.Fatal("roster signature accepted as step-up")
	}
}

func TestCheckKeywrapFloors(t *testing.T) {
	wrapped := make([]byte, 73)
	wrapped[0] = 1
	w := pvault.B64.EncodeToString(wrapped)
	salt := pvault.B64.EncodeToString(make([]byte, 16))
	ok := `{"alg":"argon2id13","opslimit":3,"memlimit":268435456,"salt":"` + salt + `"}`
	if err := pvault.CheckKeywrap("passphrase", ok, w); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"weak mem": `{"alg":"argon2id13","opslimit":3,"memlimit":1048576,"salt":"` + salt + `"}`,
		"weak ops": `{"alg":"argon2id13","opslimit":1,"memlimit":268435456,"salt":"` + salt + `"}`,
		"bad alg":  `{"alg":"scrypt","opslimit":3,"memlimit":268435456,"salt":"` + salt + `"}`,
		"bad salt": `{"alg":"argon2id13","opslimit":3,"memlimit":268435456,"salt":"AAAA"}`,
	} {
		if err := pvault.CheckKeywrap("passphrase", p, w); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := pvault.CheckKeywrap("passphrase", ok, pvault.B64.EncodeToString(wrapped[:60])); err == nil {
		t.Error("short wrap accepted")
	}
}
