package accountsec

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
)

// crockford is the Crockford base32 alphabet (no I, L, O, U).
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// BackupCodeCount is how many backup codes a confirmed TOTP setup creates.
const BackupCodeCount = 10

// GenerateBackupCode returns a code "XXXXX-XXXXX" (50 random bits).
func GenerateBackupCode() (string, error) {
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		if i == 5 {
			sb.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(32))
		if err != nil {
			return "", err
		}
		sb.WriteByte(crockford[n.Int64()])
	}
	return sb.String(), nil
}

// NormalizeBackupCode uppercases, drops separators and maps the Crockford
// look-alikes (I,L -> 1; O -> 0). It returns "" for anything that is not 10
// valid characters.
func NormalizeBackupCode(s string) string {
	var sb strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch r {
		case '-', ' ', '_':
			continue
		case 'I', 'L':
			r = '1'
		case 'O':
			r = '0'
		}
		if !strings.ContainsRune(crockford, r) {
			return ""
		}
		sb.WriteRune(r)
	}
	if sb.Len() != 10 {
		return ""
	}
	return sb.String()
}

// GenerateOTP returns a uniformly random 6-digit code.
func GenerateOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// Keys holds the sub-keys derived from the hub key.
type Keys struct {
	mac  []byte // HMAC for OTP and backup code hashes
	seal []byte // AES-256-GCM key for the TOTP secret
}

// DeriveKeys splits the hub key into independent sub-keys (HKDF-SHA256).
func DeriveKeys(hubKey []byte) (Keys, error) {
	if len(hubKey) < 16 {
		return Keys{}, errors.New("accountsec: hub key too short")
	}
	mac, err := hkdf.Key(sha256.New, hubKey, nil, "synus-hub/accountsec/hmac/v1", 32)
	if err != nil {
		return Keys{}, err
	}
	seal, err := hkdf.Key(sha256.New, hubKey, nil, "synus-hub/accountsec/seal/v1", 32)
	if err != nil {
		return Keys{}, err
	}
	return Keys{mac: mac, seal: seal}, nil
}

func (k Keys) hmacHex(parts ...string) string {
	m := hmac.New(sha256.New, k.mac)
	m.Write([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(m.Sum(nil))
}

// OTPHash is HMAC-SHA256(hubKey, "otp|"+id+"|"+code).
func (k Keys) OTPHash(id, code string) string { return k.hmacHex("otp", id, code) }

// BackupHash is HMAC-SHA256(hubKey, "bk|"+user+"|"+code) over the normalised code.
func (k Keys) BackupHash(userID, code string) string { return k.hmacHex("bk", userID, code) }

func totpAAD(userID string) []byte { return []byte("account_totp|" + userID) }

// SealTOTP encrypts the secret (AES-256-GCM, AAD "account_totp|"+user_id);
// the result is nonce||ciphertext.
func (k Keys) SealTOTP(userID, secret string) ([]byte, error) {
	b, err := aes.NewCipher(k.seal)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, []byte(secret), totpAAD(userID)), nil
}

// OpenTOTP reverses SealTOTP.
func (k Keys) OpenTOTP(userID string, blob []byte) (string, error) {
	b, err := aes.NewCipher(k.seal)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return "", err
	}
	if len(blob) < g.NonceSize() {
		return "", errors.New("accountsec: sealed totp too short")
	}
	pt, err := g.Open(nil, blob[:g.NonceSize()], blob[g.NonceSize():], totpAAD(userID))
	if err != nil {
		return "", errors.New("accountsec: cannot open totp secret")
	}
	return string(pt), nil
}
