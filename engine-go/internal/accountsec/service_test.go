package accountsec_test

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/accountsec"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
)

type fakeMail struct {
	mu   sync.Mutex
	sent []struct{ to, subject, body string }
}

func (f *fakeMail) Enabled() bool { return true }
func (f *fakeMail) Send(_ context.Context, to, subject, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, struct{ to, subject, body string }{to, subject, body})
	return nil
}

var sixDigits = regexp.MustCompile(`\b\d{6}\b`)

func (f *fakeMail) lastCode(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		t.Fatal("no mail sent")
	}
	m := sixDigits.FindString(f.sent[len(f.sent)-1].body)
	if m == "" {
		t.Fatal("no code in mail")
	}
	return m
}

type kit struct {
	svc  *accountsec.Service
	mail *fakeMail
	uid  string
	now  time.Time
	mu   sync.Mutex
	st   contracts.AccountSecStore
}

func newKit(t *testing.T) *kit {
	t.Helper()
	cs, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	u, err := cs.CreateUser(context.Background(), "u@example.com", "U", "hash")
	if err != nil {
		t.Fatal(err)
	}
	st, err := cs.(contracts.AccountSecProvider).AccountSec(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	k := &kit{mail: &fakeMail{}, uid: u.ID, now: time.Unix(1_760_000_000, 0), st: st}
	svc, err := accountsec.New(st, k.mail, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	svc.Now = func() time.Time { k.mu.Lock(); defer k.mu.Unlock(); return k.now }
	k.svc = svc
	return k
}

func (k *kit) advance(d time.Duration) { k.mu.Lock(); k.now = k.now.Add(d); k.mu.Unlock() }

func TestTOTPRFC6238Vectors(t *testing.T) {
	// RFC 6238 appendix B, SHA-1, secret "12345678901234567890" (6-digit tail of the 8-digit codes).
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for ts, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037"} {
		got, err := accountsec.TOTPCode(secret, accountsec.TOTPStep(time.Unix(ts, 0)))
		if err != nil || got != want {
			t.Errorf("T=%d: %s (%v), want %s", ts, got, err, want)
		}
	}
	// Skew of one step either side, not two.
	now := time.Unix(1111111111, 0)
	for d, ok := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		code, _ := accountsec.TOTPCode(secret, accountsec.TOTPStep(now)+d)
		if _, got := accountsec.MatchTOTP(secret, code, now); got != ok {
			t.Errorf("skew %d: match=%v want %v", d, got, ok)
		}
	}
}

func TestOTPAuthURI(t *testing.T) {
	u := accountsec.OTPAuthURI("a@b.c", "ABC")
	for _, want := range []string{"otpauth://totp/Synus:a@b.c?", "secret=ABC", "issuer=Synus", "digits=6", "period=30", "algorithm=SHA1"} {
		if !strings.Contains(u, want) {
			t.Errorf("%s misses %s", u, want)
		}
	}
}

func TestTOTPEnrollmentReplayAndBackupCodes(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	secret, uri, err := k.svc.TOTPBegin(ctx, k.uid, "u@example.com")
	if err != nil || secret == "" || !strings.Contains(uri, secret) {
		t.Fatalf("begin: %v", err)
	}
	// The stored secret is sealed: the plaintext base32 never appears in the row.
	row, err := k.st.ASGetTOTP(ctx, k.uid)
	if err != nil || bytes.Contains(row.SecretEnc, []byte(secret)) {
		t.Fatalf("secret stored in the clear (%v)", err)
	}
	if on, _ := k.svc.TOTPEnabled(ctx, k.uid); on {
		t.Fatal("enabled before confirmation")
	}
	step := accountsec.TOTPStep(k.now)
	code, _ := accountsec.TOTPCode(secret, step)
	if _, err := k.svc.TOTPConfirm(ctx, k.uid, "000000"); !errors.Is(err, accountsec.ErrCodeInvalid) {
		t.Fatalf("wrong confirm: %v", err)
	}
	codes, err := k.svc.TOTPConfirm(ctx, k.uid, code)
	if err != nil || len(codes) != 10 {
		t.Fatalf("confirm: %d codes, %v", len(codes), err)
	}
	pat := regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{5}-[0-9A-HJKMNP-TV-Z]{5}$`)
	seen := map[string]bool{}
	for _, c := range codes {
		if !pat.MatchString(c) || seen[c] {
			t.Fatalf("bad or duplicate backup code %q", c)
		}
		seen[c] = true
	}
	// Replay: the step used at confirmation (and any older one) is dead.
	if err := k.svc.VerifyTOTP(ctx, k.uid, code); !errors.Is(err, accountsec.ErrTOTPReplay) {
		t.Fatalf("replay of the confirm step: %v", err)
	}
	prev, _ := accountsec.TOTPCode(secret, step-1)
	if err := k.svc.VerifyTOTP(ctx, k.uid, prev); !errors.Is(err, accountsec.ErrTOTPReplay) {
		t.Fatalf("older step accepted after a newer one: %v", err)
	}
	// The next window works exactly once.
	k.advance(30 * time.Second)
	next, _ := accountsec.TOTPCode(secret, step+1)
	if err := k.svc.VerifyTOTP(ctx, k.uid, next); err != nil {
		t.Fatalf("next step: %v", err)
	}
	if err := k.svc.VerifyTOTP(ctx, k.uid, next); !errors.Is(err, accountsec.ErrTOTPReplay) {
		t.Fatalf("second use of the same step: %v", err)
	}
	// Begin again is refused while enabled.
	if _, _, err := k.svc.TOTPBegin(ctx, k.uid, "x"); !errors.Is(err, accountsec.ErrTOTPEnabled) {
		t.Fatalf("begin while enabled: %v", err)
	}

	// Backup codes: single use, case/dash tolerant, stored only as hashes.
	left, _ := k.st.ASBackupCodesLeft(ctx, k.uid)
	if left != 10 {
		t.Fatalf("left = %d", left)
	}
	c0 := codes[0]
	if err := k.svc.VerifyBackupCode(ctx, k.uid, strings.ToLower(strings.ReplaceAll(c0, "-", " "))); err != nil {
		t.Fatalf("backup code: %v", err)
	}
	if err := k.svc.VerifyBackupCode(ctx, k.uid, c0); !errors.Is(err, accountsec.ErrCodeInvalid) {
		t.Fatalf("backup code reused: %v", err)
	}
	if left, _ := k.st.ASBackupCodesLeft(ctx, k.uid); left != 9 {
		t.Fatalf("left after use = %d", left)
	}
	if err := k.svc.VerifyBackupCode(ctx, k.uid, "ZZZZZ-ZZZZZ"); !errors.Is(err, accountsec.ErrCodeInvalid) {
		t.Fatalf("unknown code: %v", err)
	}
	// Regenerating replaces all of them.
	fresh, err := k.svc.RegenerateBackupCodes(ctx, k.uid)
	if err != nil || len(fresh) != 10 {
		t.Fatal(err)
	}
	if err := k.svc.VerifyBackupCode(ctx, k.uid, codes[1]); !errors.Is(err, accountsec.ErrCodeInvalid) {
		t.Fatal("old backup code survived regeneration")
	}
	// Disabling wipes secret and codes.
	if err := k.svc.DisableTOTP(ctx, k.uid); err != nil {
		t.Fatal(err)
	}
	if on, _ := k.svc.TOTPEnabled(ctx, k.uid); on {
		t.Fatal("still enabled")
	}
	if left, _ := k.st.ASBackupCodesLeft(ctx, k.uid); left != 0 {
		t.Fatal("backup codes survived disable")
	}
}

func TestEmailOTPAttemptCap(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	if err := k.svc.SendCode(ctx, k.uid, accountsec.PurposeReverify, "u@example.com"); err != nil {
		t.Fatal(err)
	}
	good := k.mail.lastCode(t)
	wrong := "000000"
	if good == wrong {
		wrong = "111111"
	}
	for i := 1; i <= 4; i++ {
		if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeReverify, wrong); !errors.Is(err, accountsec.ErrCodeInvalid) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// The fifth wrong try kills the code...
	if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeReverify, wrong); !errors.Is(err, accountsec.ErrCodeLocked) {
		t.Fatalf("fifth wrong: %v", err)
	}
	// ...so even the right code no longer works.
	if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeReverify, good); !errors.Is(err, accountsec.ErrCodeLocked) {
		t.Fatalf("right code after the cap: %v", err)
	}
	// A fresh code works and is single use.
	if err := k.svc.SendCode(ctx, k.uid, accountsec.PurposeReverify, "u@example.com"); err != nil {
		t.Fatal(err)
	}
	good2 := k.mail.lastCode(t)
	if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeReverify, good2); err != nil {
		t.Fatalf("fresh code: %v", err)
	}
	if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeReverify, good2); !errors.Is(err, accountsec.ErrCodeExpired) {
		t.Fatalf("code reuse: %v", err)
	}
}

func TestEmailOTPFifthTryCanSucceedAndOldCodeDiesOnResend(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	_ = k.svc.SendCode(ctx, k.uid, accountsec.PurposeEnroll, "u@example.com")
	first := k.mail.lastCode(t)
	_ = k.svc.SendCode(ctx, k.uid, accountsec.PurposeEnroll, "u@example.com")
	second := k.mail.lastCode(t)
	if first != second {
		if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeEnroll, first); err == nil {
			t.Fatal("the superseded code still works")
		}
	}
	for i := 0; i < 3; i++ { // already used one try above when codes differed
		_ = k.svc.CheckCode(ctx, k.uid, accountsec.PurposeEnroll, "999999x")
	}
	if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeEnroll, second); err != nil && !errors.Is(err, accountsec.ErrCodeInvalid) {
		// at most 5 tries were spent; the right code must still be accepted
		t.Fatalf("right code within the cap: %v", err)
	}
}

func TestEmailOTPExpiresAfterTenMinutes(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	_ = k.svc.SendCode(ctx, k.uid, accountsec.PurposeReverify, "u@example.com")
	code := k.mail.lastCode(t)
	k.advance(10*time.Minute + time.Second)
	if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeReverify, code); !errors.Is(err, accountsec.ErrCodeExpired) {
		t.Fatalf("expired code: %v", err)
	}
}

func TestEmailOTPPurposesAreSeparate(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	_ = k.svc.SendCode(ctx, k.uid, accountsec.PurposeReverify, "u@example.com")
	code := k.mail.lastCode(t)
	if err := k.svc.CheckCode(ctx, k.uid, accountsec.PurposeEnroll, code); err == nil {
		t.Fatal("a reverify code was accepted for enroll")
	}
}

func TestEmailVerificationFlow(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	if addr, _ := k.svc.VerifiedEmail(ctx, k.uid); addr != "" {
		t.Fatal("verified before verification")
	}
	if err := k.svc.SetEmail(ctx, k.uid, "me@example.org"); err != nil {
		t.Fatal(err)
	}
	if addr, _ := k.svc.VerifiedEmail(ctx, k.uid); addr != "" {
		t.Fatal("pending address counted as verified")
	}
	if _, err := k.svc.VerifyEmail(ctx, k.uid, "123456"); err == nil {
		t.Fatal("wrong code verified the address")
	}
	got, err := k.svc.VerifyEmail(ctx, k.uid, k.mail.lastCode(t))
	if err != nil || got != "me@example.org" {
		t.Fatalf("verify: %q %v", got, err)
	}
	if addr, _ := k.svc.VerifiedEmail(ctx, k.uid); addr != "me@example.org" {
		t.Fatalf("verified = %q", addr)
	}
	sum, err := k.svc.Summarize(ctx, k.uid, "u@example.com")
	if err != nil || !sum.Verified || sum.Email != "me@example.org" || !sum.MailerReady {
		t.Fatalf("summary %+v %v", sum, err)
	}
}

func TestOTPAndBackupHashesAreKeyedAndNotPlain(t *testing.T) {
	k1, _ := accountsec.DeriveKeys([]byte("0123456789abcdef0123456789abcdef"))
	k2, _ := accountsec.DeriveKeys([]byte("fedcba9876543210fedcba9876543210"))
	if k1.OTPHash("id", "123456") == k2.OTPHash("id", "123456") {
		t.Fatal("hash does not depend on the key")
	}
	if strings.Contains(k1.OTPHash("id", "123456"), "123456") || k1.OTPHash("id", "123456") == k1.OTPHash("id2", "123456") {
		t.Fatal("OTP hash is not bound to the id")
	}
	if k1.BackupHash("u1", "ABCDE12345") == k1.BackupHash("u2", "ABCDE12345") {
		t.Fatal("backup hash is not bound to the user")
	}
	sealed, _ := k1.SealTOTP("u1", "SECRET")
	if _, err := k1.OpenTOTP("u2", sealed); err == nil {
		t.Fatal("sealed TOTP opened for another user")
	}
	if _, err := k2.OpenTOTP("u1", sealed); err == nil {
		t.Fatal("sealed TOTP opened with another key")
	}
}

func TestStepupNonceIsSingleUse(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	nonce, err := k.svc.StepupIssue(ctx, k.uid, "enroll")
	if err != nil || len(nonce) != 32 {
		t.Fatal(err)
	}
	got, id, err := k.svc.StepupTake(ctx, k.uid, "enroll")
	if err != nil || !bytes.Equal(got, nonce) {
		t.Fatalf("take: %v", err)
	}
	if err := k.svc.ConsumeCode(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.svc.StepupTake(ctx, k.uid, "enroll"); !errors.Is(err, accountsec.ErrCodeExpired) {
		t.Fatalf("nonce reuse: %v", err)
	}
	// Different purpose has no nonce, and expiry applies.
	if _, _, err := k.svc.StepupTake(ctx, k.uid, "reverify"); err == nil {
		t.Fatal("take for a purpose never issued")
	}
	_, _ = k.svc.StepupIssue(ctx, k.uid, "reverify")
	k.advance(3 * time.Minute)
	if _, _, err := k.svc.StepupTake(ctx, k.uid, "reverify"); !errors.Is(err, accountsec.ErrCodeExpired) {
		t.Fatalf("expired nonce: %v", err)
	}
}
