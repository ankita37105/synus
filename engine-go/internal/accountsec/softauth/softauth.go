// Package softauth is a minimal software WebAuthn authenticator (ES256, "none"
// attestation) for tests: it produces the JSON a browser's
// PublicKeyCredential.toJSON() would, so registration and assertion handling
// can be exercised end to end without hardware. Test support only.
package softauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"

	"github.com/fxamacker/cbor/v2"
)

var b64 = base64.RawURLEncoding

// Authenticator holds one credential.
type Authenticator struct {
	Key        *ecdsa.PrivateKey
	CredID     []byte
	UserHandle []byte
	SignCount  uint32
}

// New creates an authenticator with a fresh key and credential id.
func New() *Authenticator {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	id := make([]byte, 32)
	rand.Read(id)
	return &Authenticator{Key: k, CredID: id}
}

// CredIDB64 is the credential id as the hub stores it.
func (a *Authenticator) CredIDB64() string { return b64.EncodeToString(a.CredID) }

func rpHash(rpID string) []byte {
	h := sha256.Sum256([]byte(rpID))
	return h[:]
}

// Options is the subset of PublicKeyCredentialCreationOptions/RequestOptions JSON the authenticator reads.
type Options struct {
	Challenge string `json:"challenge"`
	User      struct {
		ID string `json:"id"`
	} `json:"user"`
}

// Register answers creation options (as returned by the hub) and returns the
// credential JSON a browser would send.
func (a *Authenticator) Register(optionsJSON []byte, origin, rpID string) (json.RawMessage, error) {
	var o Options
	if err := json.Unmarshal(optionsJSON, &o); err != nil {
		return nil, err
	}
	a.UserHandle, _ = b64.DecodeString(o.User.ID)
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.create", "challenge": o.Challenge, "origin": origin, "crossOrigin": false})
	x := a.Key.PublicKey.X.FillBytes(make([]byte, 32))
	y := a.Key.PublicKey.Y.FillBytes(make([]byte, 32))
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		return nil, err
	}
	auth := append([]byte{}, rpHash(rpID)...)
	auth = append(auth, 0x45) // UP | UV | AT
	auth = binary.BigEndian.AppendUint32(auth, 0)
	auth = append(auth, make([]byte, 16)...) // AAGUID
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(a.CredID)))
	auth = append(auth, a.CredID...)
	auth = append(auth, cose...)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"id": a.CredIDB64(), "rawId": a.CredIDB64(), "type": "public-key",
		"response":               map[string]any{"clientDataJSON": b64.EncodeToString(cd), "attestationObject": b64.EncodeToString(att)},
		"clientExtensionResults": map[string]any{},
	})
}

// Assert answers request options for challenge (base64url, as in the options).
func (a *Authenticator) Assert(challengeB64, origin, rpID string) (json.RawMessage, error) {
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": challengeB64, "origin": origin, "crossOrigin": false})
	a.SignCount++
	auth := append([]byte{}, rpHash(rpID)...)
	auth = append(auth, 0x05) // UP | UV
	auth = binary.BigEndian.AppendUint32(auth, a.SignCount)
	cdh := sha256.Sum256(cd)
	h := sha256.Sum256(append(append([]byte{}, auth...), cdh[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.Key, h[:])
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"id": a.CredIDB64(), "rawId": a.CredIDB64(), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON": b64.EncodeToString(cd), "authenticatorData": b64.EncodeToString(auth),
			"signature": b64.EncodeToString(sig), "userHandle": b64.EncodeToString(a.UserHandle),
		},
		"clientExtensionResults": map[string]any{},
	})
}
