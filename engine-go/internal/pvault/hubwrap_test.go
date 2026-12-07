package pvault

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
)

func testUVK(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestHubWrapRoundTripAndBinding(t *testing.T) {
	master := bytes.Repeat([]byte{7}, 32)
	w := NewHubWrapper(master)
	uvk := testUVK(t)
	sealed, err := w.Seal("user-a", uvk)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, B64.EncodeToString(uvk)) {
		t.Fatal("the sealed blob contains the plain key")
	}
	got, err := w.Open("user-a", sealed)
	if err != nil || !bytes.Equal(got, uvk) {
		t.Fatalf("open: %v %x", err, got)
	}
	// Bound to the user: another account cannot open it (key and AAD differ).
	if _, err := w.Open("user-b", sealed); !errors.Is(err, ErrHubWrap) {
		t.Fatalf("cross-user open: %v", err)
	}
	// Bound to the master key.
	if _, err := NewHubWrapper(bytes.Repeat([]byte{8}, 32)).Open("user-a", sealed); !errors.Is(err, ErrHubWrap) {
		t.Fatalf("wrong master key: %v", err)
	}
	// Tampering and junk are refused.
	raw, _ := DecodeB64(sealed)
	raw[len(raw)-1] ^= 1
	if _, err := w.Open("user-a", B64.EncodeToString(raw)); !errors.Is(err, ErrHubWrap) {
		t.Fatalf("tampered: %v", err)
	}
	for _, junk := range []string{"", "AAAA", "not base64!"} {
		if _, err := w.Open("user-a", junk); !errors.Is(err, ErrHubWrap) {
			t.Fatalf("junk %q: %v", junk, err)
		}
	}
	// Two seals of the same key differ (fresh nonce).
	again, _ := w.Seal("user-a", uvk)
	if again == sealed {
		t.Fatal("nonce reuse")
	}
}

func TestNoMasterKeyNoWrapper(t *testing.T) {
	if NewHubWrapper(nil) != nil || NewHubWrapper([]byte{}) != nil {
		t.Fatal("an empty master key must disable the feature")
	}
}

func TestUVKMatchesSignPub(t *testing.T) {
	uvk := testUVK(t)
	seed, err := hkdf.Key(sha256.New, uvk, nil, "pv-sign-v1", 32)
	if err != nil {
		t.Fatal(err)
	}
	pub := B64.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
	if !UVKMatchesSignPub(uvk, pub) {
		t.Fatal("the matching key was refused")
	}
	if UVKMatchesSignPub(testUVK(t), pub) || UVKMatchesSignPub(uvk[:31], pub) || UVKMatchesSignPub(uvk, "") {
		t.Fatal("a wrong key was accepted")
	}
}
