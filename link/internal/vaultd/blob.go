package vaultd

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"
)

// blobVersion is the pv1 blob header byte.
const blobVersion = 0x01

// MinBlob is 1 + 24 + 16.
const minBlob = 1 + chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead

var errBlob = errors.New("blob could not be opened")

// sealBlob returns 0x01 || nonce(24) || XChaCha20-Poly1305(key, plaintext, aad).
func sealBlob(key, plaintext []byte, aad string) ([]byte, error) {
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 1, 1+a.NonceSize()+len(plaintext)+a.Overhead())
	out[0] = blobVersion
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out = append(out, nonce...)
	return a.Seal(out, nonce, plaintext, []byte(aad)), nil
}

// openBlob reverses sealBlob. Unknown version byte, short input, wrong key or AAD all fail.
func openBlob(key, blob []byte, aad string) ([]byte, error) {
	if len(blob) < minBlob || blob[0] != blobVersion {
		return nil, errBlob
	}
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	n := a.NonceSize()
	pt, err := a.Open(nil, blob[1:1+n], blob[1+n:], []byte(aad))
	if err != nil {
		return nil, errBlob
	}
	return pt, nil
}

// AAD strings (PVAULT-CRYPTO 1).
func aadItem(user, item, typ string, ver int64) string {
	return "pv1|item|" + user + "|" + item + "|" + typ + "|" + strconv.FormatInt(ver, 10)
}

func aadNode(user, item string, ver int64) string {
	return fmt.Sprintf("pv1|node|%s|%s|%d", user, item, ver)
}

const (
	aadNodeIdentity = "pv1|node|identity"
	aadNodeRecovery = "pv1|node|recovery"
	aadNodePeerSeen = "pv1|node|peerseen"
)
