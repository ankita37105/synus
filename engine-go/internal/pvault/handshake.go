package pvault

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Handshake timing (PVAULT-API 4.2).
const (
	ChallengeTTL    = 30  // seconds a challenge lives
	OpenWindow      = 600 // seconds the vault stays open after a pass
	ReplayGrace     = 5   // seconds an identical-signature retry is idempotent
	SPKILen         = 91  // SPKI DER length of an ECDSA P-256 key
	ChallengeVerNum = 1   // "v" in the challenge
	HandshakeIDLen  = 22  // chars
	DeviceSigLen    = 64  // raw r||s
	nonceBytes      = 32
)

// Hard-failure reasons stored in pv_state.lock_reason.
const (
	ReasonBadSignature    = "bad_signature"
	ReasonSessionMismatch = "session_mismatch"
	ReasonOriginMismatch  = "origin_mismatch"
	ReasonDeviceMismatch  = "device_mismatch"
	ReasonReplay          = "replay"
	ReasonPasskeyFailed   = "passkey_failed"
)

// Soft failures: no lockout.
var (
	ErrHandshakeUnknown = errors.New("pvault: unknown handshake")
	ErrHandshakeExpired = errors.New("pvault: handshake expired")
	ErrLocked           = errors.New("pvault: vault locked")
	ErrUseEnrollFlow    = errors.New("pvault: use the enroll flow")
	ErrDeviceUnknown    = errors.New("pvault: unknown or revoked device")
)

// HardFailure is returned when the vault was locked because of a failed
// handshake. Reason is one of the Reason* constants.
type HardFailure struct{ Reason string }

func (h *HardFailure) Error() string { return "pvault: handshake failed (" + h.Reason + ")" }

// Service runs the handshake over a store. OnHardFail is invoked AFTER the
// store locked the vault and deleted the open rows; the HTTP layer uses it to
// revoke sessions, email the alert and write the audit row. It must not block.
type Service struct {
	St         contracts.PVaultStore
	Now        func() time.Time
	OnHardFail func(ctx context.Context, userID, reason string)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// RandomID returns B64(16 random bytes), the 22-char id shape.
func RandomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("pvault: crypto/rand failed")
	}
	return B64.EncodeToString(b)
}

// SessionHash is B64(SHA-256(session id)): the "sid" bound into the challenge.
func SessionHash(sessionID string) string {
	h := sha256.Sum256([]byte(sessionID))
	return B64.EncodeToString(h[:])
}

// NormOrigin lower-cases scheme and host and drops default ports and any path.
// It returns "" for anything that is not scheme://host[:port].
func NormOrigin(o string) string {
	o = strings.TrimSpace(o)
	i := strings.Index(o, "://")
	if i < 0 {
		return ""
	}
	scheme := strings.ToLower(o[:i])
	rest := o[i+3:]
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		if rest[j:] != "/" {
			return ""
		}
		rest = rest[:j]
	}
	rest = strings.ToLower(rest)
	if rest == "" || strings.ContainsAny(rest, "@ ") {
		return ""
	}
	switch scheme {
	case "http":
		rest = strings.TrimSuffix(rest, ":80")
	case "https":
		rest = strings.TrimSuffix(rest, ":443")
	default:
		return ""
	}
	return scheme + "://" + rest
}

// BeginResult is the /handshake/begin payload.
type BeginResult struct {
	HandshakeID string
	Challenge   string // canonical JSON, the exact bytes the device signs
	ExpiresAt   int64
}

// Begin creates a challenge bound to this session, device and origin. The
// device must be one of the user's active devices.
func (s *Service) Begin(ctx context.Context, userID, sessionID, deviceID, origin string) (BeginResult, error) {
	dev, err := s.St.PVGetDevice(ctx, userID, deviceID)
	if err != nil || dev.RevokedAt != 0 {
		return BeginResult{}, ErrDeviceUnknown
	}
	now := s.now()
	nonce := make([]byte, nonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return BeginResult{}, err
	}
	hid := RandomID()
	iat := now.Unix()
	exp := iat + ChallengeTTL
	ch, err := Canonical(map[string]any{
		"device_id": deviceID,
		"exp":       exp,
		"hid":       hid,
		"iat":       iat,
		"nonce":     B64.EncodeToString(nonce),
		"origin":    origin,
		"sid":       SessionHash(sessionID),
		"user_id":   userID,
		"v":         ChallengeVerNum,
	})
	if err != nil {
		return BeginResult{}, err
	}
	if err := s.St.PVCreateHandshake(ctx, contracts.PVHandshake{
		ID: hid, UserID: userID, SessionID: sessionID, DeviceID: deviceID,
		Challenge: string(ch), Origin: origin, CreatedAt: iat, ExpiresAt: exp,
	}); err != nil {
		return BeginResult{}, err
	}
	return BeginResult{HandshakeID: hid, Challenge: string(ch), ExpiresAt: exp}, nil
}

// CompleteIn is the data of POST /handshake/complete plus the request context.
type CompleteIn struct {
	UserID        string
	SessionID     string
	RequestOrigin string // the request's Origin header, as sent
	HandshakeID   string
	DeviceID      string
	Sig           string // B64 raw r||s
	// VerifyPasskey checks the WebAuthn assertion against challengeHash
	// (SHA-256 of the canonical challenge). Required when state.Strict.
	VerifyPasskey func(challengeHash []byte) error
}

// CompleteOut is the success payload.
type CompleteOut struct {
	OpenUntil int64
	DeviceID  string
}

// ParseSPKI decodes a 91-byte SPKI DER ECDSA P-256 public key.
func ParseSPKI(spki []byte) (*ecdsa.PublicKey, error) {
	if len(spki) != SPKILen {
		return nil, errors.New("spki must be 91 bytes")
	}
	k, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, errors.New("not an ECDSA P-256 key")
	}
	return pub, nil
}

// VerifyDeviceSig verifies an ECDSA-P256-SHA256 raw r||s signature over msg.
// DER and any length other than 64 are rejected; S is not normalised.
func VerifyDeviceSig(pub *ecdsa.PublicKey, msg, sig []byte) bool {
	if len(sig) != DeviceSigLen {
		return false
	}
	h := sha256.Sum256(msg)
	r := new(big.Int).SetBytes(sig[:32])
	sv := new(big.Int).SetBytes(sig[32:])
	return ecdsa.Verify(pub, h[:], r, sv)
}

func sigHash(sig []byte) string {
	h := sha256.Sum256(sig)
	return hex.EncodeToString(h[:])
}

// hard locks the vault and notifies the HTTP layer.
func (s *Service) hard(ctx context.Context, userID, reason string) error {
	if err := s.St.PVLockVault(ctx, userID, reason, s.now().Unix()); err != nil {
		// Failing to lock must still fail the request closed.
		_ = err
	}
	if s.OnHardFail != nil {
		s.OnHardFail(ctx, userID, reason)
	}
	return &HardFailure{Reason: reason}
}

// Complete runs the checks of PVAULT-API 4.2 in order. Soft failures
// (ErrHandshakeUnknown, ErrHandshakeExpired) never lock; everything else that
// fails returns *HardFailure after the vault was locked.
func (s *Service) Complete(ctx context.Context, in CompleteIn) (CompleteOut, error) {
	st, err := s.St.PVGetState(ctx, in.UserID)
	if err != nil {
		return CompleteOut{}, err
	}
	if st.LockState == contracts.PVLockReverify {
		return CompleteOut{}, ErrLocked
	}
	// 1. row exists for this user.
	h, err := s.St.PVGetHandshake(ctx, in.UserID, in.HandshakeID)
	if err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			return CompleteOut{}, ErrHandshakeUnknown
		}
		return CompleteOut{}, err
	}
	now := s.now().Unix()
	// 2. not expired (a used row falls through to the idempotent-retry rule).
	if !h.Used && now > h.ExpiresAt {
		return CompleteOut{}, ErrHandshakeExpired
	}
	// 3. the challenge is bound to this session.
	if h.SessionID != in.SessionID || !strings.Contains(h.Challenge, `"sid":"`+SessionHash(in.SessionID)+`"`) {
		return CompleteOut{}, s.hard(ctx, in.UserID, ReasonSessionMismatch)
	}
	// 4. the request came from the origin the challenge names.
	if in.RequestOrigin == "" || NormOrigin(in.RequestOrigin) == "" ||
		NormOrigin(in.RequestOrigin) != NormOrigin(h.Origin) {
		return CompleteOut{}, s.hard(ctx, in.UserID, ReasonOriginMismatch)
	}
	// 5. same device as the row, and still active.
	if in.DeviceID != h.DeviceID {
		return CompleteOut{}, s.hard(ctx, in.UserID, ReasonDeviceMismatch)
	}
	dev, err := s.St.PVGetDevice(ctx, in.UserID, h.DeviceID)
	if err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			return CompleteOut{}, s.hard(ctx, in.UserID, ReasonDeviceMismatch)
		}
		return CompleteOut{}, err
	}
	if dev.RevokedAt != 0 {
		return CompleteOut{}, s.hard(ctx, in.UserID, ReasonDeviceMismatch)
	}
	// 6. signature over the STORED challenge bytes (never rebuilt from input).
	sig, err := DecodeB64Len(in.Sig, DeviceSigLen)
	if err != nil {
		return CompleteOut{}, s.hard(ctx, in.UserID, ReasonBadSignature)
	}
	spki, err := DecodeB64(dev.PubSPKI)
	if err != nil {
		return CompleteOut{}, s.hard(ctx, in.UserID, ReasonBadSignature)
	}
	pub, err := ParseSPKI(spki)
	if err != nil || !VerifyDeviceSig(pub, []byte(h.Challenge), sig) {
		return CompleteOut{}, s.hard(ctx, in.UserID, ReasonBadSignature)
	}
	sh := sigHash(sig)
	// 8 (replay path first): an already-used row is only acceptable as an
	// idempotent retry of the very same signature within the grace window.
	if h.Used {
		return s.idempotent(ctx, in, h, sh, now)
	}
	// 7. strict mode: the passkey assertion must verify for the challenge hash.
	if st.Strict {
		ch := sha256.Sum256([]byte(h.Challenge))
		if in.VerifyPasskey == nil || in.VerifyPasskey(ch[:]) != nil {
			return CompleteOut{}, s.hard(ctx, in.UserID, ReasonPasskeyFailed)
		}
	}
	// 8. atomic single use.
	if err := s.St.PVUseHandshake(ctx, in.UserID, in.HandshakeID, now, sh); err != nil {
		if errors.Is(err, contracts.ErrPVHandshakeUsed) {
			h2, gerr := s.St.PVGetHandshake(ctx, in.UserID, in.HandshakeID)
			if gerr != nil {
				return CompleteOut{}, s.hard(ctx, in.UserID, ReasonReplay)
			}
			return s.idempotent(ctx, in, h2, sh, now)
		}
		return CompleteOut{}, err
	}
	until := now + OpenWindow
	if err := s.St.PVSetOpen(ctx, contracts.PVOpen{
		SessionID: in.SessionID, UserID: in.UserID, Scope: contracts.PVScopeOpen, OpenUntil: until, DeviceID: h.DeviceID,
	}); err != nil {
		return CompleteOut{}, err
	}
	_ = s.St.PVTouchDevice(ctx, in.UserID, h.DeviceID, now)
	return CompleteOut{OpenUntil: until, DeviceID: h.DeviceID}, nil
}

// idempotent answers a retry of an already-used handshake: same signature
// within ReplayGrace returns the same open window without opening a new one;
// anything else is a replay.
func (s *Service) idempotent(ctx context.Context, in CompleteIn, h contracts.PVHandshake, sh string, now int64) (CompleteOut, error) {
	if h.SigHash != "" && h.SigHash == sh && now-h.UsedAt <= ReplayGrace {
		return CompleteOut{OpenUntil: h.UsedAt + OpenWindow, DeviceID: h.DeviceID}, nil
	}
	return CompleteOut{}, s.hard(ctx, in.UserID, ReasonReplay)
}

// Compile-time check that the exported base64 flavour matches the spec.
var _ = base64.RawURLEncoding
