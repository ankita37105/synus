package contracts

import "context"

// Account security persistence contract (docs/specs/PVAULT-API.md 8, 11):
// verified email, email OTPs, TOTP, backup codes, passkeys and WebAuthn
// ceremony state. Secrets are stored hashed (OTPs, backup codes) or sealed
// (TOTP secret); this layer never sees plaintext.

// AccountSecProvider is implemented by stores that host the account security tables.
type AccountSecProvider interface {
	AccountSec(ctx context.Context) (AccountSecStore, error)
}

// AccountEmail is the verified-address record.
type AccountEmail struct {
	Email        string // verified address ("" until verified)
	VerifiedAt   int64
	PendingEmail string
}

// AccountOTP is one email one-time code (hash only).
type AccountOTP struct {
	ID        string
	UserID    string
	Purpose   string // email_verify | reverify | enroll
	Target    string
	CodeHash  string
	Attempts  int
	ExpiresAt int64
	UsedAt    int64
	CreatedAt int64
}

// AccountTOTP is the sealed TOTP secret.
type AccountTOTP struct {
	SecretEnc   []byte
	ConfirmedAt int64
	LastStep    int64
	CreatedAt   int64
}

// AccountPasskey is a registered WebAuthn credential.
type AccountPasskey struct {
	ID         string // credential id, B64
	Name       string
	PublicKey  []byte
	SignCount  int64
	Transports string // JSON array
	AAGUID     string // "<hex aaguid>:<flags byte>" (flags are needed to validate assertions)
	PRF        bool
	CreatedAt  int64
	LastUsedAt int64
}

// AccountChallenge is short-lived WebAuthn ceremony state.
type AccountChallenge struct {
	ID        string
	UserID    string
	Kind      string // passkey_register | passkey_assert
	Data      string
	ExpiresAt int64
}

// AccountSecStore is the persistence seam of the account security features.
type AccountSecStore interface {
	// ---- email ----
	ASGetEmail(ctx context.Context, userID string) (AccountEmail, error) // zero value when none
	ASSetPendingEmail(ctx context.Context, userID, pending string, now int64) error
	// ASVerifyEmail promotes pending_email to email and stamps verified_at.
	ASVerifyEmail(ctx context.Context, userID string, now int64) (string, error)

	// ---- OTP ----
	// ASCreateOTP stores o and invalidates the user's earlier unused codes of
	// the same purpose.
	ASCreateOTP(ctx context.Context, o AccountOTP) error
	// ASLatestOTP returns the newest unused, unexpired code of the purpose.
	ASLatestOTP(ctx context.Context, userID, purpose string, now int64) (AccountOTP, error)
	// ASBumpOTP increments attempts and returns the new count.
	ASBumpOTP(ctx context.Context, id string) (int, error)
	// ASUseOTP atomically marks the code used; false when it already was.
	ASUseOTP(ctx context.Context, id string, now int64) (bool, error)

	// ---- TOTP ----
	// ASPutTOTP stores a pending (unconfirmed) secret, replacing any pending
	// one; it fails with ErrConflict when a confirmed secret exists.
	ASPutTOTP(ctx context.Context, userID string, secretEnc []byte, now int64) error
	ASGetTOTP(ctx context.Context, userID string) (AccountTOTP, error)
	ASConfirmTOTP(ctx context.Context, userID string, step, now int64) error
	// ASAdvanceTOTPStep sets last_step=step only if step > last_step; false on replay.
	ASAdvanceTOTPStep(ctx context.Context, userID string, step int64) (bool, error)
	// ASDeleteTOTP wipes the secret and the backup codes.
	ASDeleteTOTP(ctx context.Context, userID string) error

	// ---- backup codes ----
	ASReplaceBackupCodes(ctx context.Context, userID string, hashes []string) error
	// ASUseBackupCode atomically consumes the code; false when unknown or used.
	ASUseBackupCode(ctx context.Context, userID, hash string, now int64) (bool, error)
	ASBackupCodesLeft(ctx context.Context, userID string) (int, error)

	// ---- passkeys ----
	ASAddPasskey(ctx context.Context, userID string, p AccountPasskey) error
	ASListPasskeys(ctx context.Context, userID string) ([]AccountPasskey, error)
	ASUpdatePasskeyUse(ctx context.Context, userID, id string, signCount, now int64) error
	ASDeletePasskey(ctx context.Context, userID, id string) error

	// ---- WebAuthn ceremony state ----
	ASPutChallenge(ctx context.Context, c AccountChallenge) error
	// ASTakeChallenge returns and deletes the unexpired challenge (single use).
	ASTakeChallenge(ctx context.Context, userID, id, kind string, now int64) (AccountChallenge, error)
	// ASCleanup deletes expired OTPs and challenges.
	ASCleanup(ctx context.Context, now int64) error
}
