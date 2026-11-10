package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
)

// normalizeKey derives a fixed 32-byte AES-256 key from an arbitrary-length
// master secret so callers can pass any passphrase or raw key material.
func normalizeKey(master []byte) []byte {
	sum := sha256.Sum256(master)
	return sum[:]
}

// newGCM builds an AES-GCM AEAD from the store's normalized master key.
func (s *Store) newGCM() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.masterKey)
	if err != nil {
		return nil, fmt.Errorf("store: aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("store: gcm: %w", err)
	}
	return gcm, nil
}

// seal encrypts plaintext with AES-GCM, returning nonce||ciphertext.
func (s *Store) seal(plaintext []byte) ([]byte, error) {
	gcm, err := s.newGCM()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("store: nonce: %w", err)
	}
	// Seal appends the ciphertext to the nonce prefix so the result is
	// self-contained (nonce travels with the ciphertext).
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// open reverses seal, splitting the stored nonce||ciphertext and decrypting.
func (s *Store) open(sealed []byte) ([]byte, error) {
	gcm, err := s.newGCM()
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(sealed) < ns {
		return nil, fmt.Errorf("store: sealed secret too short")
	}
	nonce, ct := sealed[:ns], sealed[ns:]
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, fmt.Errorf("store: decrypt api key: %w", err)
	}
	return pt, nil
}
