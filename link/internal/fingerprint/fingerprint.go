// Package fingerprint formats short human-comparable key fingerprints.
package fingerprint

import (
	"crypto/sha256"
	"encoding/base32"
	"strings"
)

// Of is SHA-256 of the raw key bytes, first 20 bytes, base32 (RFC 4648 alphabet,
// no padding) in groups of 4 joined by '-' (docs/SYNUS-API.md, "Node key pinning").
// The hub (wire.PubKeyFingerprint) and the browser compute the same value.
func Of(raw []byte) string {
	sum := sha256.Sum256(raw)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:20])
	parts := make([]string, 0, len(s)/4)
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-")
}
