package vaultd

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// totpSpec holds the parameters parsed from a base32 secret or an otpauth:// URI.
type totpSpec struct {
	key    []byte
	digits int
	period int
	algo   func() hash.Hash
}

func parseTOTP(s string) (*totpSpec, error) {
	s = strings.TrimSpace(s)
	spec := &totpSpec{digits: 6, period: 30, algo: sha1.New}
	secret := s
	if strings.HasPrefix(strings.ToLower(s), "otpauth://") {
		u, err := url.Parse(s)
		if err != nil {
			return nil, errors.New("bad otpauth uri")
		}
		q := u.Query()
		secret = q.Get("secret")
		if d, err := strconv.Atoi(q.Get("digits")); err == nil && (d == 6 || d == 7 || d == 8) {
			spec.digits = d
		}
		if p, err := strconv.Atoi(q.Get("period")); err == nil && p > 0 && p <= 300 {
			spec.period = p
		}
		switch strings.ToUpper(q.Get("algorithm")) {
		case "SHA256":
			spec.algo = sha256.New
		case "SHA512":
			spec.algo = sha512.New
		}
	}
	secret = strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "=", "").Replace(secret))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil || len(key) == 0 {
		return nil, errors.New("bad totp secret")
	}
	spec.key = key
	return spec, nil
}

// code computes the RFC 6238 / RFC 4226 code at t and the seconds it stays valid.
func (s *totpSpec) code(t time.Time) (string, int) {
	step := uint64(t.Unix()) / uint64(s.period)
	var ctr [8]byte
	binary.BigEndian.PutUint64(ctr[:], step)
	m := hmac.New(s.algo, s.key)
	m.Write(ctr[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < s.digits; i++ {
		mod *= 10
	}
	validFor := s.period - int(t.Unix()%int64(s.period))
	return fmt.Sprintf("%0*d", s.digits, bin%mod), validFor
}
