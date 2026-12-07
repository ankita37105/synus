package pvault

// hubwrap.go: the "hub" key wrap. By owner decision a valid login session opens
// the Private Vault on any browser, so the hub keeps the user vault key (UVK)
// sealed under a key derived from SYNUS_MASTER_KEY. This ends vault zero
// knowledge on purpose: anyone holding both the database and the master key can
// open a user's vault. The blob never leaves the hub in sealed form; the plain
// UVK is returned only to that user's own authenticated browser session.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
)

const (
	// HubWrapLabel is the HKDF label of the hub wrap key (the user id goes into info and AAD).
	HubWrapLabel   = "synus-pvault-hub-wrap-v1"
	hubWrapVersion = 1
)

// ErrHubWrap is returned for a blob that does not open (wrong user, key or tampering).
var ErrHubWrap = errors.New("pvault: hub wrap does not open")

// HubWrapper seals and opens UVKs under a per-user key derived from the master key.
type HubWrapper struct{ master []byte }

// NewHubWrapper returns nil when master is empty (the feature is then off).
func NewHubWrapper(master []byte) *HubWrapper {
	if len(master) == 0 {
		return nil
	}
	return &HubWrapper{master: append([]byte(nil), master...)}
}

func (h *HubWrapper) gcm(userID string) (cipher.AEAD, error) {
	k, err := hkdf.Key(sha256.New, h.master, nil, HubWrapLabel+"|"+userID, 32)
	if err != nil {
		return nil, err
	}
	defer clear(k)
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Seal returns base64url(version | nonce | AES-256-GCM(uvk)) bound to userID.
func (h *HubWrapper) Seal(userID string, uvk []byte) (string, error) {
	g, err := h.gcm(userID)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	out := append([]byte{hubWrapVersion}, nonce...)
	out = g.Seal(out, nonce, uvk, []byte(userID))
	return B64.EncodeToString(out), nil
}

// Open reverses Seal.
func (h *HubWrapper) Open(userID, blob string) ([]byte, error) {
	raw, err := DecodeB64(blob)
	if err != nil {
		return nil, ErrHubWrap
	}
	g, err := h.gcm(userID)
	if err != nil {
		return nil, err
	}
	if len(raw) < 1+g.NonceSize()+g.Overhead() || raw[0] != hubWrapVersion {
		return nil, ErrHubWrap
	}
	n := g.NonceSize()
	uvk, err := g.Open(nil, raw[1:1+n], raw[1+n:], []byte(userID))
	if err != nil {
		return nil, ErrHubWrap
	}
	return uvk, nil
}

// UVKMatchesSignPub reports whether uvk derives the vault signing key signPubB64
// (HKDF "pv-sign-v1", PVAULT-CRYPTO), so a garbled deposit cannot replace a good one.
func UVKMatchesSignPub(uvk []byte, signPubB64 string) bool {
	if len(uvk) != 32 {
		return false
	}
	seed, err := hkdf.Key(sha256.New, uvk, nil, "pv-sign-v1", 32)
	if err != nil {
		return false
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return B64.EncodeToString(pub) == signPubB64
}
