// Package vaultd implements synus-vaultd, the per-server Private Vault daemon.
//
// Formats and protocol: docs/specs/PVAULT-NODE.md (frames, socket) and
// docs/specs/PVAULT-CRYPTO.md (blob, roster, inbox). The daemon holds its own X25519
// key, the item keys the user's browser granted to this server, and the records at rest.
// Secret values leave the process only through narrowly scoped ops (fill, http,
// totp_fill, session_apply act inside the daemon; exec_env is the single op that
// returns values, and only to the synus-secrets CLI under an approval token).
package vaultd

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// Version is the daemon version reported in pv.hello (overridden by the binary).
var Version = "0.1.0"

// b64 is the spec's only base64: URL-safe, no padding (PVAULT-CRYPTO 0).
var b64 = base64.RawURLEncoding

func enc(b []byte) string { return b64.EncodeToString(b) }

// dec decodes strict URL-safe unpadded base64 and rejects '+', '/' and '='.
func dec(s string) ([]byte, error) {
	if strings.ContainsAny(s, "+/=") {
		return nil, errors.New("not url-safe unpadded base64")
	}
	return b64.DecodeString(s)
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("vaultd: no randomness: " + err.Error())
	}
	return b
}

// newID is a 22-char client-style id: B64(16 random bytes).
func newID() string { return enc(randBytes(16)) }

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// pad is ISO/IEC 7816-4 padding to a multiple of block (libsodium sodium_pad).
func pad(b []byte, block int) []byte {
	n := len(b) + 1
	if r := n % block; r != 0 {
		n += block - r
	}
	out := make([]byte, n)
	copy(out, b)
	out[len(b)] = 0x80
	return out
}

// unpad reverses pad.
func unpad(b []byte) ([]byte, error) {
	i := len(b) - 1
	for i >= 0 && b[i] == 0 {
		i--
	}
	if i < 0 || b[i] != 0x80 {
		return nil, errors.New("bad padding")
	}
	return b[:i], nil
}

// siteHash is the node-local file name for a session: B64(SHA-256("pv1|site|" || normOrigin)).
func siteHash(normOrigin string) string {
	sum := sha256.Sum256([]byte("pv1|site|" + normOrigin))
	return enc(sum[:])
}

var validIDChars = func() [256]bool {
	var t [256]bool
	for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-" {
		t[c] = true
	}
	return t
}()

// validID reports whether s is a 1..64 char [A-Za-z0-9_-] identifier (safe as a file name).
func validID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !validIDChars[s[i]] {
			return false
		}
	}
	return true
}

// Error is a coded error. Messages are short, human and never contain secret values.
type Error struct {
	Code string
	Msg  string
	// Data carries small non-secret detail for the caller (site_owned_elsewhere: {"owner": server name}).
	Data map[string]string
}

func (e *Error) Error() string { return e.Code + ": " + e.Msg }

func errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// codeOf extracts the code of err (internal when it is not an *Error).
func codeOf(err error) (string, string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Code, e.Msg
	}
	return "internal", "internal error"
}
