package accountsec

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/mailer"
)

// OTP parameters (PVAULT-API 8).
const (
	OTPTTL         = 10 * time.Minute
	OTPMaxAttempts = 5
)

// Purposes of email codes.
const (
	PurposeEmailVerify = "email_verify"
	PurposeReverify    = "reverify"
	PurposeEnroll      = "enroll"
)

// Errors returned by the service. Handlers map them to HTTP codes.
var (
	ErrMailerDisabled = errors.New("accountsec: mailer not configured")
	ErrNoVerifiedMail = errors.New("accountsec: no verified email")
	ErrCodeInvalid    = errors.New("accountsec: invalid code")
	ErrCodeExpired    = errors.New("accountsec: no live code")
	ErrCodeLocked     = errors.New("accountsec: too many attempts; request a new code")
	ErrTOTPEnabled    = errors.New("accountsec: 2FA already enabled")
	ErrTOTPNotSetup   = errors.New("accountsec: 2FA is not set up")
	ErrTOTPReplay     = errors.New("accountsec: code already used")
)

// Service bundles the store, mailer and derived keys.
type Service struct {
	Store contracts.AccountSecStore
	Mail  mailer.Mailer
	keys  Keys
	Now   func() time.Time
}

// New builds the service from the hub key.
func New(st contracts.AccountSecStore, m mailer.Mailer, hubKey []byte) (*Service, error) {
	k, err := DeriveKeys(hubKey)
	if err != nil {
		return nil, err
	}
	if m == nil {
		m = mailer.Disabled{}
	}
	return &Service{Store: st, Mail: m, keys: k, Now: time.Now}, nil
}

// Keys exposes the derived keys (tests, hashing helpers).
func (s *Service) Keys() Keys { return s.keys }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// MailerEnabled reports whether email can be sent.
func (s *Service) MailerEnabled() bool { return s.Mail != nil && s.Mail.Enabled() }

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("accountsec: crypto/rand failed")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---- email ----

// VerifiedEmail returns the verified address ("" when none).
func (s *Service) VerifiedEmail(ctx context.Context, userID string) (string, error) {
	e, err := s.Store.ASGetEmail(ctx, userID)
	if err != nil {
		return "", err
	}
	if e.VerifiedAt == 0 {
		return "", nil
	}
	return e.Email, nil
}

// SendCode creates an email OTP for purpose and mails it to target.
func (s *Service) SendCode(ctx context.Context, userID, purpose, target string) error {
	if !s.MailerEnabled() {
		return ErrMailerDisabled
	}
	code, err := GenerateOTP()
	if err != nil {
		return err
	}
	id := newID()
	now := s.now()
	if err := s.Store.ASCreateOTP(ctx, contracts.AccountOTP{
		ID: id, UserID: userID, Purpose: purpose, Target: target,
		CodeHash: s.keys.OTPHash(id, code), ExpiresAt: now.Add(OTPTTL).Unix(), CreatedAt: now.Unix(),
	}); err != nil {
		return err
	}
	subject, body := codeMail(purpose, code)
	if err := s.Mail.Send(ctx, target, subject, body); err != nil {
		return err
	}
	return nil
}

func codeMail(purpose, code string) (string, string) {
	what := "verify your email address"
	switch purpose {
	case PurposeReverify:
		what = "unlock your Synus Private Vault"
	case PurposeEnroll:
		what = "add this browser to your Synus Private Vault"
	}
	return "Your Synus code: " + code,
		"Use this code to " + what + ":\n\n    " + code + "\n\nIt expires in 10 minutes and works once. " +
			"If you did not ask for it, ignore this email; nobody can use it without your password."
}

// VerifyCode checks a 6-digit email code for purpose without consuming it: at
// most OTPMaxAttempts tries per code (the attempt is charged before comparing so
// concurrent guesses cannot exceed the cap), then the code is dead. On success
// it returns the code's id; call ConsumeCode once the whole proof is complete.
func (s *Service) VerifyCode(ctx context.Context, userID, purpose, code string) (string, error) {
	otp, err := s.Store.ASLatestOTP(ctx, userID, purpose, s.now().Unix())
	if errors.Is(err, contracts.ErrNotFound) {
		return "", ErrCodeExpired
	}
	if err != nil {
		return "", err
	}
	n, err := s.Store.ASBumpOTP(ctx, otp.ID)
	if err != nil {
		return "", err
	}
	if n > OTPMaxAttempts {
		return "", ErrCodeLocked
	}
	if !hmacEqual(otp.CodeHash, s.keys.OTPHash(otp.ID, strings.TrimSpace(code))) {
		if n >= OTPMaxAttempts {
			return "", ErrCodeLocked
		}
		return "", ErrCodeInvalid
	}
	return otp.ID, nil
}

// ConsumeCode marks a verified code used (single use).
func (s *Service) ConsumeCode(ctx context.Context, otpID string) error {
	used, err := s.Store.ASUseOTP(ctx, otpID, s.now().Unix())
	if err != nil {
		return err
	}
	if !used {
		return ErrCodeInvalid
	}
	return nil
}

// CheckCode verifies and consumes an email code.
func (s *Service) CheckCode(ctx context.Context, userID, purpose, code string) error {
	id, err := s.VerifyCode(ctx, userID, purpose, code)
	if err != nil {
		return err
	}
	return s.ConsumeCode(ctx, id)
}

// StepupTTL is how long a step-up nonce lives.
const StepupTTL = 2 * time.Minute

// StepupIssue creates the nonce of the factor-free fallback (PVAULT-API 5). The
// nonce is public to the caller; it is kept in account_otps (purpose
// "stepup_<purpose>", nonce in target) so no extra table is needed.
func (s *Service) StepupIssue(ctx context.Context, userID, purpose string) ([]byte, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	n64 := base64.RawURLEncoding.EncodeToString(nonce)
	id := newID()
	now := s.now()
	return nonce, s.Store.ASCreateOTP(ctx, contracts.AccountOTP{
		ID: id, UserID: userID, Purpose: "stepup_" + purpose, Target: n64,
		CodeHash: s.keys.OTPHash(id, n64), ExpiresAt: now.Add(StepupTTL).Unix(), CreatedAt: now.Unix(),
	})
}

// StepupTake returns the live nonce for the purpose and charges one try (max
// OTPMaxAttempts signature attempts per nonce). Call ConsumeCode(otpID) after a
// valid signature.
func (s *Service) StepupTake(ctx context.Context, userID, purpose string) (nonce []byte, otpID string, err error) {
	otp, err := s.Store.ASLatestOTP(ctx, userID, "stepup_"+purpose, s.now().Unix())
	if errors.Is(err, contracts.ErrNotFound) {
		return nil, "", ErrCodeExpired
	}
	if err != nil {
		return nil, "", err
	}
	n, err := s.Store.ASBumpOTP(ctx, otp.ID)
	if err != nil {
		return nil, "", err
	}
	if n > OTPMaxAttempts {
		return nil, "", ErrCodeLocked
	}
	raw, err := base64.RawURLEncoding.DecodeString(otp.Target)
	if err != nil {
		return nil, "", ErrCodeInvalid
	}
	return raw, otp.ID, nil
}

// SetEmail stores a pending address and mails it a verification code.
func (s *Service) SetEmail(ctx context.Context, userID, email string) error {
	if !s.MailerEnabled() {
		return ErrMailerDisabled
	}
	if err := s.Store.ASSetPendingEmail(ctx, userID, email, s.now().Unix()); err != nil {
		return err
	}
	return s.SendCode(ctx, userID, PurposeEmailVerify, email)
}

// VerifyEmail checks the code and promotes the pending address.
func (s *Service) VerifyEmail(ctx context.Context, userID, code string) (string, error) {
	if err := s.CheckCode(ctx, userID, PurposeEmailVerify, code); err != nil {
		return "", err
	}
	return s.Store.ASVerifyEmail(ctx, userID, s.now().Unix())
}

// ---- TOTP ----

// TOTPEnabled reports whether a confirmed TOTP secret exists.
func (s *Service) TOTPEnabled(ctx context.Context, userID string) (bool, error) {
	t, err := s.Store.ASGetTOTP(ctx, userID)
	if errors.Is(err, contracts.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return t.ConfirmedAt != 0, nil
}

// TOTPBegin creates a pending secret and returns it with its otpauth URI.
func (s *Service) TOTPBegin(ctx context.Context, userID, accountLabel string) (secret, uri string, err error) {
	if on, err := s.TOTPEnabled(ctx, userID); err != nil {
		return "", "", err
	} else if on {
		return "", "", ErrTOTPEnabled
	}
	secret, err = GenerateTOTPSecret()
	if err != nil {
		return "", "", err
	}
	enc, err := s.keys.SealTOTP(userID, secret)
	if err != nil {
		return "", "", err
	}
	if err := s.Store.ASPutTOTP(ctx, userID, enc, s.now().Unix()); err != nil {
		return "", "", err
	}
	return secret, OTPAuthURI(accountLabel, secret), nil
}

func (s *Service) totpSecret(ctx context.Context, userID string) (string, contracts.AccountTOTP, error) {
	t, err := s.Store.ASGetTOTP(ctx, userID)
	if errors.Is(err, contracts.ErrNotFound) {
		return "", t, ErrTOTPNotSetup
	}
	if err != nil {
		return "", t, err
	}
	sec, err := s.keys.OpenTOTP(userID, t.SecretEnc)
	return sec, t, err
}

// TOTPConfirm activates the pending secret when code matches, and returns the
// ten backup codes (shown once; only hashes are stored).
func (s *Service) TOTPConfirm(ctx context.Context, userID, code string) ([]string, error) {
	sec, t, err := s.totpSecret(ctx, userID)
	if err != nil {
		return nil, err
	}
	if t.ConfirmedAt != 0 {
		return nil, ErrTOTPEnabled
	}
	step, ok := MatchTOTP(sec, code, s.now())
	if !ok {
		return nil, ErrCodeInvalid
	}
	if err := s.Store.ASConfirmTOTP(ctx, userID, step, s.now().Unix()); err != nil {
		return nil, err
	}
	return s.RegenerateBackupCodes(ctx, userID)
}

// RegenerateBackupCodes replaces all backup codes with ten fresh ones.
func (s *Service) RegenerateBackupCodes(ctx context.Context, userID string) ([]string, error) {
	codes := make([]string, 0, BackupCodeCount)
	hashes := make([]string, 0, BackupCodeCount)
	for len(codes) < BackupCodeCount {
		c, err := GenerateBackupCode()
		if err != nil {
			return nil, err
		}
		codes = append(codes, c)
		hashes = append(hashes, s.keys.BackupHash(userID, NormalizeBackupCode(c)))
	}
	if err := s.Store.ASReplaceBackupCodes(ctx, userID, hashes); err != nil {
		return nil, err
	}
	return codes, nil
}

// VerifyTOTP checks a live authenticator code (+-1 step) and rejects replay of
// a step that was already accepted.
func (s *Service) VerifyTOTP(ctx context.Context, userID, code string) error {
	sec, t, err := s.totpSecret(ctx, userID)
	if err != nil {
		return err
	}
	if t.ConfirmedAt == 0 {
		return ErrTOTPNotSetup
	}
	step, ok := MatchTOTP(sec, code, s.now())
	if !ok {
		return ErrCodeInvalid
	}
	adv, err := s.Store.ASAdvanceTOTPStep(ctx, userID, step)
	if err != nil {
		return err
	}
	if !adv {
		return ErrTOTPReplay
	}
	return nil
}

// VerifyBackupCode consumes a backup code (single use).
func (s *Service) VerifyBackupCode(ctx context.Context, userID, code string) error {
	n := NormalizeBackupCode(code)
	if n == "" {
		return ErrCodeInvalid
	}
	ok, err := s.Store.ASUseBackupCode(ctx, userID, s.keys.BackupHash(userID, n), s.now().Unix())
	if err != nil {
		return err
	}
	if !ok {
		return ErrCodeInvalid
	}
	return nil
}

// VerifySecondFactor accepts either a TOTP code or a backup code.
func (s *Service) VerifySecondFactor(ctx context.Context, userID, totp, backup string) error {
	if strings.TrimSpace(backup) != "" {
		return s.VerifyBackupCode(ctx, userID, backup)
	}
	if strings.TrimSpace(totp) == "" {
		return ErrCodeInvalid
	}
	return s.VerifyTOTP(ctx, userID, totp)
}

// DisableTOTP wipes the secret and the backup codes.
func (s *Service) DisableTOTP(ctx context.Context, userID string) error {
	return s.Store.ASDeleteTOTP(ctx, userID)
}

// Summary is the data behind GET /api/account/security.
type Summary struct {
	Email       string
	Verified    bool
	TOTP        bool
	BackupLeft  int
	Passkeys    int
	MailerReady bool
}

// Summarize collects the account security state; loginEmail is the account's
// login address, shown until another one is verified.
func (s *Service) Summarize(ctx context.Context, userID, loginEmail string) (Summary, error) {
	e, err := s.Store.ASGetEmail(ctx, userID)
	if err != nil {
		return Summary{}, err
	}
	sum := Summary{Email: loginEmail, MailerReady: s.MailerEnabled()}
	if e.VerifiedAt != 0 {
		sum.Email, sum.Verified = e.Email, true
	}
	if sum.TOTP, err = s.TOTPEnabled(ctx, userID); err != nil {
		return Summary{}, err
	}
	if sum.TOTP {
		if sum.BackupLeft, err = s.Store.ASBackupCodesLeft(ctx, userID); err != nil {
			return Summary{}, err
		}
	}
	pks, err := s.Store.ASListPasskeys(ctx, userID)
	if err != nil {
		return Summary{}, err
	}
	sum.Passkeys = len(pks)
	return sum, nil
}

// Describe is a one-line error text safe to show users.
func Describe(err error) string {
	switch {
	case errors.Is(err, ErrCodeLocked):
		return "too many wrong tries; request a new code"
	case errors.Is(err, ErrCodeExpired):
		return "no active code; request a new one"
	case errors.Is(err, ErrCodeInvalid):
		return "that code is not valid"
	case errors.Is(err, ErrTOTPReplay):
		return "that code was already used; wait for the next one"
	}
	return fmt.Sprint("could not verify: ", "internal error")
}
