// Package accountsec implements the hub's account security building blocks:
// TOTP (RFC 6238) with single-use backup codes, email one-time codes and
// WebAuthn passkeys. Secrets at rest are hashed (OTPs, backup codes) or sealed
// (TOTP secret) with keys derived from the hub key; nothing here returns a
// stored secret except the one-time display of a freshly generated one.
package accountsec

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	totpDigits = 6
	totpPeriod = 30
	totpSkew   = 1 // accept +-1 step
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret returns a fresh 160-bit secret, RFC 4648 base32 without padding.
func GenerateTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return b32.EncodeToString(b), nil
}

// TOTPStep is the RFC 6238 time step of t.
func TOTPStep(t time.Time) int64 { return t.Unix() / totpPeriod }

// TOTPCode computes the 6-digit code of the base32 secret at the time step.
func TOTPCode(secretB32 string, step int64) (string, error) {
	key, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(secretB32)))
	if err != nil {
		return "", fmt.Errorf("accountsec: bad totp secret")
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, bin%1000000), nil
}

// MatchTOTP returns the matching time step (within +-1 of now) for code, if any.
// The comparison is constant-time per candidate. Replay protection (rejecting a
// step that was already accepted) is the caller's job via the store.
func MatchTOTP(secretB32, code string, now time.Time) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != totpDigits {
		return 0, false
	}
	cur := TOTPStep(now)
	var found int64
	ok := false
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		want, err := TOTPCode(secretB32, cur+d)
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			found, ok = cur+d, true
		}
	}
	return found, ok
}

// OTPAuthURI builds the provisioning URI (SHA1, 6 digits, 30 s).
func OTPAuthURI(email, secretB32 string) string {
	label := url.PathEscape("Synus:" + email)
	return "otpauth://totp/" + label + "?secret=" + secretB32 + "&issuer=Synus&digits=6&period=30&algorithm=SHA1"
}
