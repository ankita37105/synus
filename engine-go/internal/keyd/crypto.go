package keyd

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"
)

// Blob versions (first byte).
const (
	BlobV1 = 0x01 // legacy: AES-256-GCM envelope under a master-derived KEK
	BlobV2 = 0x02 // per-user DEK, XChaCha20-Poly1305
	BlobZK = 0x03 // zero-knowledge: sealed under a user-held connector key
)

const (
	kekInfoV2        = "synus-keyd/kek/v2"
	kekInfoConnector = "synus-connectors-v1"
	kekInfoHubKey    = "synus-hub/hub-secrets/kek/v1"
	dekLen           = 32
)

var errBadBlob = errors.New("keyd: invalid blob")

// IsV1 reports whether blob is in the legacy format.
func IsV1(blob []byte) bool { return len(blob) > 0 && blob[0] == BlobV1 }

// IsZK reports whether blob is a zero-knowledge (lease-key) blob.
func IsZK(blob []byte) bool { return len(blob) > 0 && blob[0] == BlobZK }

func deriveKEKv2(ikm []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, ikm, nil, kekInfoV2, 32)
}

func v2AAD(purpose, userID, objectID string) []byte {
	return []byte("keyd|v2|" + purpose + "|" + userID + "|" + objectID)
}

func zkAAD(userID, connectorID string) []byte {
	return []byte("keyd|zk|" + userID + "|" + connectorID)
}

func dekAAD(userID string, ver int) []byte {
	return []byte("keyd|dek|" + userID + "|" + strconv.Itoa(ver))
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		panic("keyd: crypto/rand: " + err.Error())
	}
	return b
}

// wrapDEK = 0x01 | nonce(24) | XChaCha20-Poly1305(KEK, DEK, AAD).
func wrapDEK(kek, dek []byte, userID string, ver int) ([]byte, error) {
	a, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, err
	}
	n := randBytes(chacha20poly1305.NonceSizeX)
	out := append([]byte{0x01}, n...)
	return a.Seal(out, n, dek, dekAAD(userID, ver)), nil
}

func unwrapDEK(kek, wrapped []byte, userID string, ver int) ([]byte, error) {
	if len(wrapped) < 1+chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead || wrapped[0] != 0x01 {
		return nil, errBadBlob
	}
	a, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, err
	}
	n := wrapped[1 : 1+chacha20poly1305.NonceSizeX]
	dek, err := a.Open(nil, n, wrapped[1+chacha20poly1305.NonceSizeX:], dekAAD(userID, ver))
	if err != nil {
		return nil, errBadBlob
	}
	return dek, nil
}

// SealV2: 0x02 | ver(u32 BE) | nonce(24) | ct||tag.
func sealV2(dek []byte, ver int, purpose, userID, objectID string, pt []byte) ([]byte, error) {
	a, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return nil, err
	}
	n := randBytes(chacha20poly1305.NonceSizeX)
	out := make([]byte, 5, 5+len(n)+len(pt)+chacha20poly1305.Overhead)
	out[0] = BlobV2
	binary.BigEndian.PutUint32(out[1:], uint32(ver))
	out = append(out, n...)
	return a.Seal(out, n, pt, v2AAD(purpose, userID, objectID)), nil
}

// v2Version returns the DEK version a v2 blob was sealed under.
func v2Version(blob []byte) (int, error) {
	if len(blob) < 5+chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead || blob[0] != BlobV2 {
		return 0, errBadBlob
	}
	return int(binary.BigEndian.Uint32(blob[1:5])), nil
}

func openV2(dek []byte, purpose, userID, objectID string, blob []byte) ([]byte, error) {
	if _, err := v2Version(blob); err != nil {
		return nil, err
	}
	a, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return nil, err
	}
	n := blob[5 : 5+chacha20poly1305.NonceSizeX]
	pt, err := a.Open(nil, n, blob[5+chacha20poly1305.NonceSizeX:], v2AAD(purpose, userID, objectID))
	if err != nil {
		return nil, errBadBlob
	}
	return pt, nil
}

func sealZK(dek []byte, userID, connectorID string, pt []byte) ([]byte, error) {
	a, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return nil, err
	}
	n := randBytes(chacha20poly1305.NonceSizeX)
	out := append([]byte{BlobZK}, n...)
	return a.Seal(out, n, pt, zkAAD(userID, connectorID)), nil
}

func openZK(dek []byte, userID, connectorID string, blob []byte) ([]byte, error) {
	if len(blob) < 1+chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead || blob[0] != BlobZK {
		return nil, errBadBlob
	}
	a, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return nil, err
	}
	n := blob[1 : 1+chacha20poly1305.NonceSizeX]
	pt, err := a.Open(nil, n, blob[1+chacha20poly1305.NonceSizeX:], zkAAD(userID, connectorID))
	if err != nil {
		return nil, errBadBlob
	}
	return pt, nil
}

// ---- v1 (legacy; layout unchanged) ----

func v1KEKInfo(purpose string) (string, bool) {
	switch purpose {
	case PurposeConnector, PurposeConnectorClient, PurposeConnectorPending:
		return kekInfoConnector, true
	case PurposeHubKey, "model_key":
		return kekInfoHubKey, true
	}
	return "", false
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func v1AAD(userID, id string) []byte { return []byte(userID + "|" + id) }

func openV1(m1 []byte, purpose, userID, objectID string, blob []byte) ([]byte, error) {
	info, ok := v1KEKInfo(purpose)
	if !ok || len(m1) == 0 {
		return nil, errBadBlob
	}
	const ns, wrapped = 12, dekLen + 16
	if len(blob) < 1+ns+wrapped+ns+16 || blob[0] != BlobV1 {
		return nil, errBadBlob
	}
	kek, err := hkdf.Key(sha256.New, m1, nil, info, 32)
	if err != nil {
		return nil, err
	}
	kg, err := gcm(kek)
	if err != nil {
		return nil, err
	}
	ad := v1AAD(userID, objectID)
	p := 1
	dek, err := kg.Open(nil, blob[p:p+ns], blob[p+ns:p+ns+wrapped], ad)
	if err != nil {
		return nil, errBadBlob
	}
	defer clear(dek)
	p += ns + wrapped
	dg, err := gcm(dek)
	if err != nil {
		return nil, err
	}
	pt, err := dg.Open(nil, blob[p:p+ns], blob[p+ns:], ad)
	if err != nil {
		return nil, errBadBlob
	}
	return pt, nil
}

// SealV1 writes the legacy layout (used by the in-process fallback only).
func sealV1(m1 []byte, purpose, userID, objectID string, pt []byte) ([]byte, error) {
	info, ok := v1KEKInfo(purpose)
	if !ok {
		return nil, fmt.Errorf("keyd: no v1 format for purpose %q", purpose)
	}
	const ns = 12
	kek, err := hkdf.Key(sha256.New, m1, nil, info, 32)
	if err != nil {
		return nil, err
	}
	dek := randBytes(dekLen)
	defer clear(dek)
	kg, err := gcm(kek)
	if err != nil {
		return nil, err
	}
	dg, err := gcm(dek)
	if err != nil {
		return nil, err
	}
	ad := v1AAD(userID, objectID)
	wn, n := randBytes(ns), randBytes(ns)
	out := append([]byte{BlobV1}, wn...)
	out = kg.Seal(out, wn, dek, ad)
	out = append(out, n...)
	return dg.Seal(out, n, pt, ad), nil
}

// SealLegacy produces a v1 blob exactly like the pre-keyd hub did. It exists
// for migration tests and tooling; production code writes v2.
func SealLegacy(m1 []byte, purpose, userID, objectID string, pt []byte) ([]byte, error) {
	return sealV1(m1, purpose, userID, objectID, pt)
}
