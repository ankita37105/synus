package connectors

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
)

// Blob layout (same envelope scheme as internal/hubkeys, distinct KEK):
// version(1) | wrapNonce(12) | wrappedDEK(32+16) | nonce(12) | ciphertext+tag.
// A random 256-bit data key per record encrypts the payload with AES-256-GCM;
// the data key is wrapped by a KEK derived from the master key via
// HKDF-SHA256 (info "synus-connectors-v1"). Both layers use the AAD, so a blob
// cannot be moved to another user or connector.
const (
	blobVersion = 1
	blobZK      = 0x03 // keyd zero-knowledge blob (see internal/keyd)
	kekInfo     = "synus-connectors-v1"
	nonceSize   = 12
	dekSize     = 32
)

func newGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func deriveKEK(master []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, master, nil, kekInfo, 32)
}

func aad(userID, id string) []byte { return []byte(userID + "|" + id) }

func seal(master []byte, userID, id string, plaintext []byte) ([]byte, error) {
	kek, err := deriveKEK(master)
	if err != nil {
		return nil, fmt.Errorf("connectors: kek: %w", err)
	}
	dek := make([]byte, dekSize)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, err
	}
	defer clear(dek)
	kg, err := newGCM(kek)
	if err != nil {
		return nil, err
	}
	dg, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	ad := aad(userID, id)
	wn := make([]byte, nonceSize)
	n := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, wn); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(rand.Reader, n); err != nil {
		return nil, err
	}
	out := []byte{blobVersion}
	out = append(out, wn...)
	out = kg.Seal(out, wn, dek, ad)
	out = append(out, n...)
	out = dg.Seal(out, n, plaintext, ad)
	return out, nil
}

func open(master []byte, userID, id string, blob []byte) ([]byte, error) {
	wrapped := dekSize + 16
	if len(blob) < 1+nonceSize+wrapped+nonceSize+16 || blob[0] != blobVersion {
		return nil, ErrBadBlob
	}
	kek, err := deriveKEK(master)
	if err != nil {
		return nil, err
	}
	kg, err := newGCM(kek)
	if err != nil {
		return nil, err
	}
	ad := aad(userID, id)
	p := 1
	wn := blob[p : p+nonceSize]
	p += nonceSize
	dek, err := kg.Open(nil, wn, blob[p:p+wrapped], ad)
	if err != nil {
		return nil, ErrBadBlob
	}
	defer clear(dek)
	p += wrapped
	n := blob[p : p+nonceSize]
	p += nonceSize
	dg, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	pt, err := dg.Open(nil, n, blob[p:], ad)
	if err != nil {
		return nil, ErrBadBlob
	}
	return pt, nil
}
