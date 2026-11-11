package httpapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// sessionTTL is how long an issued session token stays valid.
const sessionTTL = 30 * 24 * time.Hour

var (
	errBadToken     = errors.New("invalid session token")
	errExpiredToken = errors.New("session token expired")
)

// scopeUser is the only token scope: a normal user session. The scope field stays
// inside the signed payload so other scopes can be added later.
const scopeUser = "u"

// validUserID bounds the user ids a token may carry. User ids flow into
// per-user vault filenames, so anything outside this charset is rejected at
// verification time as defence in depth against path traversal.
var validUserID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// bcryptSem caps concurrent bcrypt work (login/register/password change) at
// NumCPU so a burst of logins cannot occupy every core and starve ordinary
// requests; excess callers queue.
var bcryptSem = make(chan struct{}, max(1, runtime.NumCPU()))

// hashPassword returns a bcrypt hash suitable for storage in users.pw_hash.
func hashPassword(plain string) (string, error) {
	bcryptSem <- struct{}{}
	defer func() { <-bcryptSem }()
	h, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// checkPassword reports whether plain matches the stored bcrypt hash.
func checkPassword(hash, plain string) bool {
	bcryptSem <- struct{}{}
	defer func() { <-bcryptSem }()
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// tokenSigner issues and verifies stateless, HMAC-signed session tokens.
// A token is "<payload>.<sig>" where payload is base64url("<userID>|<expiryUnix>|<scope>")
// and sig is base64url(HMAC-SHA256(secret, payload)). No server-side session
// store is needed, which keeps the single-VPS footprint small.
type tokenSigner struct {
	secret []byte
}

// newTokenSigner returns a signer. If secret is empty a random 32-byte secret
// is generated so tokens are still unforgeable within a single process
// lifetime; supply a stable secret via Deps.TokenSecret to survive restarts.
func newTokenSigner(secret []byte) *tokenSigner {
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			// A failing CSPRNG must NOT degrade to a predictable/zero signing
			// key (that would make every session token forgeable). Fail the
			// boot instead — the operator should supply a stable Deps.TokenSecret.
			panic(fmt.Sprintf("httpapi: cannot generate session signing secret: %v", err))
		}
	}
	return &tokenSigner{secret: secret}
}

func (s *tokenSigner) sign(payload string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// issue mints a user-scoped ("u") token for userID valid for sessionTTL.
func (s *tokenSigner) issue(userID string) string {
	return s.issueScoped(userID, scopeUser)
}

// issueScoped mints a signed, stateless (not session-bound) token for userID
// with the given scope. Only used when no session store is wired (and by
// tests); production logins mint session-bound tokens via issueSession.
func (s *tokenSigner) issueScoped(userID, scope string) string {
	exp := time.Now().Add(sessionTTL).Unix()
	raw := userID + "|" + strconv.FormatInt(exp, 10) + "|" + scope
	payload := base64.RawURLEncoding.EncodeToString([]byte(raw))
	return payload + "." + s.sign(payload)
}

// issueSession mints a user-scoped token bound to the server-side session
// sessionID: payload "<userID>|<exp>|u|<sessionID>". Deleting the session row
// revokes the token even though its signature and expiry remain valid.
func (s *tokenSigner) issueSession(userID, sessionID string) string {
	exp := time.Now().Add(sessionTTL).Unix()
	raw := userID + "|" + strconv.FormatInt(exp, 10) + "|" + scopeUser + "|" + sessionID
	payload := base64.RawURLEncoding.EncodeToString([]byte(raw))
	return payload + "." + s.sign(payload)
}

// sessionIDPattern bounds the session id carried in a token.
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// newSessionID returns a fresh 192-bit URL-safe session id.
func newSessionID() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("httpapi: cannot generate session id: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// verify validates a token's signature and expiry and returns the userID.
// It accepts any scope; callers that care about scope use verifyScoped.
func (s *tokenSigner) verify(token string) (string, error) {
	userID, _, err := s.verifyScoped(token)
	return userID, err
}

// verifyScoped validates a token's signature, expiry, userID charset and scope
// and returns the userID and scope. Tokens without a known scope (including
// legacy two-field tokens) are rejected.
func (s *tokenSigner) verifyScoped(token string) (string, string, error) {
	uid, scope, _, err := s.verifySession(token)
	return uid, scope, err
}

// verifySession is verifyScoped that also returns the bound session id ("" for
// a stateless token). The session id is inside the signed payload, so it cannot
// be swapped without the signing secret.
func (s *tokenSigner) verifySession(token string) (string, string, string, error) {
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || sig == "" {
		return "", "", "", errBadToken
	}
	expect := s.sign(payload)
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expect)) != 1 {
		return "", "", "", errBadToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", "", "", errBadToken
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 && len(parts) != 4 {
		return "", "", "", errBadToken
	}
	userID, expStr, scope := parts[0], parts[1], parts[2]
	sessionID := ""
	if len(parts) == 4 {
		sessionID = parts[3]
		if !sessionIDPattern.MatchString(sessionID) {
			return "", "", "", errBadToken
		}
	}
	if !validUserID.MatchString(userID) {
		return "", "", "", errBadToken
	}
	if scope != scopeUser {
		return "", "", "", errBadToken
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return "", "", "", errBadToken
	}
	if time.Now().Unix() >= exp {
		return "", "", "", errExpiredToken
	}
	return userID, scope, sessionID, nil
}

// ---- login rate limiting ----

const (
	loginMaxAttempts = 10
	loginWindow      = 15 * time.Minute
	loginMaxKeys     = 10000
)

type rateEntry struct {
	count int
	start time.Time
}

// Limiter is the pluggable rate-limit seam: Allow charges one attempt to every
// key and reports whether all of them are still within budget.
//
// TODO(ratelimit): internal/ratelimit (in progress) will provide a shared,
// restart-safe implementation. Wire it through Deps.NewLimiter; until then
// every limiter is the in-process rateLimiter below.
type Limiter interface {
	Allow(keys ...string) bool
}

// rateLimiter is a small, bounded, in-memory fixed-window limiter used to slow
// password brute force. Keys are e.g. "ip:<addr>" and
// "acct:<email>". The map never exceeds maxKeys entries: expired windows are
// pruned first and, if still full, an arbitrary entry is evicted.
type rateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	maxKeys int
	now     func() time.Time
	m       map[string]*rateEntry
}

func newRateLimiter(limit int, window time.Duration, maxKeys int) *rateLimiter {
	return &rateLimiter{
		limit: limit, window: window, maxKeys: maxKeys,
		now: time.Now, m: make(map[string]*rateEntry),
	}
}

// allow records one attempt against every key and reports whether all keys are
// still within the limit. Every key is charged even if one is already over, so
// rotating one dimension (e.g. the account) does not reset the other.
func (l *rateLimiter) allow(keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	ok := true
	for _, k := range keys {
		e := l.m[k]
		if e == nil || now.Sub(e.start) >= l.window {
			if e == nil && len(l.m) >= l.maxKeys {
				l.evictLocked(now)
			}
			e = &rateEntry{start: now}
			l.m[k] = e
		}
		e.count++
		if e.count > l.limit {
			ok = false
		}
	}
	return ok
}

// Allow implements Limiter.
func (l *rateLimiter) Allow(keys ...string) bool { return l.allow(keys...) }

func (l *rateLimiter) evictLocked(now time.Time) {
	for k, e := range l.m {
		if now.Sub(e.start) >= l.window {
			delete(l.m, k)
		}
	}
	for k := range l.m {
		if len(l.m) < l.maxKeys {
			return
		}
		delete(l.m, k)
	}
}

func (l *rateLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}

// bearerToken extracts a token from an "Authorization: Bearer <t>" header value.
func bearerToken(authHeader string) (string, bool) {
	const prefix = "Bearer "
	if len(authHeader) <= len(prefix) || !strings.EqualFold(authHeader[:len(prefix)], prefix) {
		return "", false
	}
	return strings.TrimSpace(authHeader[len(prefix):]), true
}

// randomID returns a short URL-safe random identifier for rows and events.
func randomID(prefix string) string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + base64.RawURLEncoding.EncodeToString(b)
}
