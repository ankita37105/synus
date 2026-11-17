package accountsec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/synus/hub/internal/contracts"
)

// Passkey ceremony kinds stored in account_challenges.
const (
	KindPasskeyRegister = "passkey_register"
	challengeTTL        = 5 * time.Minute
)

// ErrPasskeyInvalid wraps every WebAuthn verification failure.
var ErrPasskeyInvalid = errors.New("accountsec: passkey verification failed")

// passkeyUser adapts an account to webauthn.User. The user handle is a hash of
// the user id so it is opaque and always within the 64-byte limit.
type passkeyUser struct {
	id    string
	label string
	creds []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte {
	h := sha256.Sum256([]byte("synus-passkey-user|" + u.id))
	return h[:]
}
func (u passkeyUser) WebAuthnName() string                       { return u.label }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.label }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// RPFromOrigin derives the WebAuthn relying party id (host without port) and
// the exact origin string from "scheme://host[:port]".
func RPFromOrigin(origin string) (rpID, normOrigin string, err error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", errors.New("accountsec: invalid origin")
	}
	return u.Hostname(), u.Scheme + "://" + u.Host, nil
}

func (s *Service) wa(origin string) (*webauthn.WebAuthn, error) {
	rpID, o, err := RPFromOrigin(origin)
	if err != nil {
		return nil, err
	}
	return webauthn.New(&webauthn.Config{RPDisplayName: "Synus", RPID: rpID, RPOrigins: []string{o}})
}

func credFromRow(p contracts.AccountPasskey) (webauthn.Credential, error) {
	id, err := base64.RawURLEncoding.DecodeString(p.ID)
	if err != nil {
		return webauthn.Credential{}, err
	}
	var transports []protocol.AuthenticatorTransport
	_ = json.Unmarshal([]byte(p.Transports), &transports)
	aag, flagsStr, _ := strings.Cut(p.AAGUID, ":")
	aaguid, _ := hex.DecodeString(aag)
	flags, _ := strconv.Atoi(flagsStr)
	return webauthn.Credential{
		ID:        id,
		PublicKey: p.PublicKey,
		Transport: transports,
		Flags:     webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(flags)),
		Authenticator: webauthn.Authenticator{
			AAGUID:    aaguid,
			SignCount: uint32(p.SignCount),
		},
	}, nil
}

func (s *Service) userFor(ctx context.Context, userID, label string) (passkeyUser, []contracts.AccountPasskey, error) {
	rows, err := s.Store.ASListPasskeys(ctx, userID)
	if err != nil {
		return passkeyUser{}, nil, err
	}
	u := passkeyUser{id: userID, label: label}
	for _, r := range rows {
		c, err := credFromRow(r)
		if err != nil {
			continue
		}
		u.creds = append(u.creds, c)
	}
	return u, rows, nil
}

// PasskeyBegin starts a registration ceremony and returns the
// PublicKeyCredentialCreationOptions (inner object) as JSON. The `prf`
// extension is requested so the browser learns whether the authenticator
// supports it.
func (s *Service) PasskeyBegin(ctx context.Context, userID, label, origin string) (json.RawMessage, error) {
	wa, err := s.wa(origin)
	if err != nil {
		return nil, err
	}
	u, _, err := s.userFor(ctx, userID, label)
	if err != nil {
		return nil, err
	}
	creation, session, err := wa.BeginRegistration(u,
		webauthn.WithExclusions(webauthn.Credentials(u.creds).CredentialDescriptors()),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementPreferred),
		webauthn.WithExtensions(protocol.AuthenticationExtensions{"prf": map[string]any{}}),
	)
	if err != nil {
		return nil, fmt.Errorf("accountsec: begin passkey registration: %w", err)
	}
	data, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	id := "pkreg_" + userID
	// One pending registration per user: replace any earlier one.
	_, _ = s.Store.ASTakeChallenge(ctx, userID, id, KindPasskeyRegister, 0)
	_ = s.Store.ASCleanup(ctx, s.now().Unix())
	if err := s.Store.ASPutChallenge(ctx, contracts.AccountChallenge{
		ID: id, UserID: userID, Kind: KindPasskeyRegister, Data: string(data),
		ExpiresAt: s.now().Add(challengeTTL).Unix(),
	}); err != nil {
		return nil, err
	}
	return json.Marshal(creation.Response)
}

// PasskeyFinish completes registration from the AuthenticatorAttestationResponse
// credential JSON and stores the passkey. It returns the credential id (B64url).
func (s *Service) PasskeyFinish(ctx context.Context, userID, label, origin, name string, credential json.RawMessage, prfEnabled bool) (string, error) {
	wa, err := s.wa(origin)
	if err != nil {
		return "", err
	}
	ch, err := s.Store.ASTakeChallenge(ctx, userID, "pkreg_"+userID, KindPasskeyRegister, s.now().Unix())
	if err != nil {
		return "", ErrPasskeyInvalid
	}
	var session webauthn.SessionData
	if err := json.Unmarshal([]byte(ch.Data), &session); err != nil {
		return "", ErrPasskeyInvalid
	}
	parsed, err := protocol.ParseCredentialCreationResponseBody(normalizeCredential(credential))
	if err != nil {
		return "", ErrPasskeyInvalid
	}
	u, _, err := s.userFor(ctx, userID, label)
	if err != nil {
		return "", err
	}
	cred, err := wa.CreateCredential(u, session, parsed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPasskeyInvalid, err)
	}
	tr, _ := json.Marshal(cred.Transport)
	id := base64.RawURLEncoding.EncodeToString(cred.ID)
	err = s.Store.ASAddPasskey(ctx, userID, contracts.AccountPasskey{
		ID: id, Name: name, PublicKey: cred.PublicKey, SignCount: int64(cred.Authenticator.SignCount),
		Transports: string(tr),
		AAGUID:     hex.EncodeToString(cred.Authenticator.AAGUID) + ":" + strconv.Itoa(int(cred.Flags.ProtocolValue())),
		PRF:        prfEnabled, CreatedAt: s.now().Unix(),
	})
	return id, err
}

// AssertionOptions builds PublicKeyCredentialRequestOptions (inner object) for a
// strict-mode handshake. The challenge is exactly the given bytes
// (SHA-256 of the canonical handshake challenge).
func (s *Service) AssertionOptions(ctx context.Context, userID, origin string, challenge []byte) (json.RawMessage, error) {
	wa, err := s.wa(origin)
	if err != nil {
		return nil, err
	}
	u, _, err := s.userFor(ctx, userID, "")
	if err != nil {
		return nil, err
	}
	if len(u.creds) == 0 {
		return nil, ErrPasskeyInvalid
	}
	assertion, _, err := wa.BeginLogin(u,
		webauthn.WithChallenge(challenge),
		webauthn.WithUserVerification(protocol.VerificationRequired),
	)
	if err != nil {
		return nil, fmt.Errorf("accountsec: begin passkey assertion: %w", err)
	}
	return json.Marshal(assertion.Response)
}

// VerifyAssertion validates a WebAuthn assertion whose challenge must equal the
// given bytes, for one of the user's registered passkeys, and bumps the stored
// sign counter.
func (s *Service) VerifyAssertion(ctx context.Context, userID, origin string, challenge []byte, assertion json.RawMessage) error {
	wa, err := s.wa(origin)
	if err != nil {
		return ErrPasskeyInvalid
	}
	u, rows, err := s.userFor(ctx, userID, "")
	if err != nil {
		return err
	}
	if len(u.creds) == 0 {
		return ErrPasskeyInvalid
	}
	rpID, _, _ := RPFromOrigin(origin)
	allowed := make([][]byte, 0, len(u.creds))
	for _, c := range u.creds {
		allowed = append(allowed, c.ID)
	}
	session := webauthn.SessionData{
		Challenge:            base64.RawURLEncoding.EncodeToString(challenge),
		RelyingPartyID:       rpID,
		UserID:               u.WebAuthnID(),
		AllowedCredentialIDs: allowed,
		Expires:              s.now().Add(time.Minute),
		UserVerification:     protocol.VerificationRequired,
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(normalizeCredential(assertion))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPasskeyInvalid, err)
	}
	cred, err := wa.ValidateLogin(u, session, parsed)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPasskeyInvalid, err)
	}
	id := base64.RawURLEncoding.EncodeToString(cred.ID)
	// A sign counter that went backwards means the credential may be cloned: a hard
	// failure for strict handshakes.
	if cred.Authenticator.CloneWarning {
		log.Printf("accountsec: passkey clone warning (sign counter regression) user=%s credential=%s", userID, id)
		return fmt.Errorf("%w: sign counter regression (possible cloned authenticator)", ErrPasskeyInvalid)
	}
	for _, r := range rows {
		if r.ID == id {
			_ = s.Store.ASUpdatePasskeyUse(ctx, userID, id, int64(cred.Authenticator.SignCount), s.now().Unix())
		}
	}
	return nil
}

// normalizeCredential fills the two members browsers' toJSON() omit or rename:
// "type" (always "public-key") and "rawId" (defaults to "id", both base64url).
func normalizeCredential(raw json.RawMessage) io.Reader {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return bytes.NewReader(raw)
	}
	if _, ok := m["type"]; !ok {
		m["type"] = json.RawMessage(`"public-key"`)
	}
	if _, ok := m["rawId"]; !ok {
		if id, ok := m["id"]; ok {
			m["rawId"] = id
		}
	}
	out, err := json.Marshal(m)
	if err != nil {
		return bytes.NewReader(raw)
	}
	return bytes.NewReader(out)
}
