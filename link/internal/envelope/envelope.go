// Package envelope parses and validates the sealed secret envelope (v1) and keeps
// the per-secret replay state: docs/SYNUS-API.md, "Sealed envelope".
//
// The hub relays the sealed blob plus display metadata (frame.meta, frame.label).
// Only the envelope is authenticated (it was sealed in the user's browser), so the
// node takes every security-relevant field from it and ignores frame.meta entirely.
package envelope

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// IDPattern is the secret id syntax shared with the browser and hub.
var IDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidID reports whether id is an acceptable secret id.
func ValidID(id string) bool { return IDPattern.MatchString(id) }

// Kinds.
const (
	KindModel = "model"
	KindEnv   = "env"
	// KindPlatformToken is a gateway bot token (Telegram, Discord, Slack): Env names the .env variable.
	KindPlatformToken = "platform_token"
)

// PlatformTokenEnv is the allowlist of .env names a platform_token envelope may set
// (mirrors engine-go wire.PlatformTokenEnv).
var PlatformTokenEnv = []string{"TELEGRAM_BOT_TOKEN", "DISCORD_BOT_TOKEN", "SLACK_BOT_TOKEN", "SLACK_APP_TOKEN"}

// ValidPlatformEnv reports whether name may be set by a platform_token secret.
func ValidPlatformEnv(name string) bool {
	for _, n := range PlatformTokenEnv {
		if n == name {
			return true
		}
	}
	return false
}

// Creds is the value of a kind=env envelope.
type Creds struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Extra    string `json:"extra"`
}

// Envelope is the decrypted plaintext of a push_secret.
type Envelope struct {
	V            int    `json:"v"`
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Provider     string `json:"provider,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	DefaultModel string `json:"default_model,omitempty"`
	SiteURL      string `json:"site_url,omitempty"`
	Env          string `json:"env,omitempty"` // platform_token: the .env variable to set
	// Label is optional: the contract does not list it, but when the browser seals it the
	// node prefers it over the (unauthenticated) frame label.
	Label string `json:"label,omitempty"`
	TS    int64  `json:"ts"`

	// Exactly one of these is set, per Kind.
	APIKey string `json:"-"`
	Token  string `json:"-"` // platform_token value
	Creds  *Creds `json:"-"`
}

// ErrNotEnvelope means the plaintext is not a v1 JSON envelope (e.g. a legacy bare key).
var ErrNotEnvelope = errors.New("sealed payload is not a v1 envelope")

// Parse decodes and validates an envelope and checks it against the frame's id and kind.
func Parse(plaintext []byte, frameID, frameKind string) (*Envelope, error) {
	var raw struct {
		Envelope
		Value json.RawMessage `json:"value"`
	}
	dec := json.NewDecoder(bytes.NewReader(plaintext))
	if err := dec.Decode(&raw); err != nil {
		return nil, ErrNotEnvelope
	}
	if dec.More() {
		return nil, ErrNotEnvelope
	}
	e := raw.Envelope
	if e.V != 1 {
		return nil, fmt.Errorf("unsupported envelope version %d", e.V)
	}
	if !ValidID(e.ID) {
		return nil, errors.New("envelope id is invalid")
	}
	if e.ID != frameID {
		return nil, errors.New("envelope id does not match the frame secret_id")
	}
	if e.Kind != frameKind {
		return nil, errors.New("envelope kind does not match the frame kind")
	}
	if e.TS <= 0 {
		return nil, errors.New("envelope ts is missing")
	}
	for _, f := range []string{e.Provider, e.BaseURL, e.DefaultModel, e.SiteURL, e.Label, e.Env} {
		if strings.ContainsAny(f, "\r\n\x00") || len(f) > 2048 {
			return nil, errors.New("envelope field contains control characters or is too long")
		}
	}
	switch e.Kind {
	case KindModel:
		var key string
		if err := json.Unmarshal(raw.Value, &key); err != nil {
			return nil, errors.New("model envelope value must be a string")
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, errors.New("model envelope value is empty")
		}
		if e.Provider == "" {
			return nil, errors.New("model envelope has no provider")
		}
		e.APIKey = key
	case KindEnv:
		var c Creds
		if err := json.Unmarshal(raw.Value, &c); err != nil || bytes.HasPrefix(bytes.TrimSpace(raw.Value), []byte("null")) {
			return nil, errors.New("env envelope value must be an object")
		}
		e.Creds = &c
	case KindPlatformToken:
		var tok string
		if err := json.Unmarshal(raw.Value, &tok); err != nil {
			return nil, errors.New("platform_token envelope value must be a string")
		}
		tok = strings.TrimSpace(tok)
		if tok == "" || len(tok) > 1024 {
			return nil, errors.New("platform_token envelope value is empty or too long")
		}
		if !ValidPlatformEnv(e.Env) {
			return nil, errors.New("platform_token envelope names a variable that is not allowed")
		}
		e.Token = tok
	default:
		return nil, errors.New("unknown envelope kind")
	}
	return &e, nil
}

// Wipe zeroes the secret value fields (best effort; Go strings are immutable).
func (e *Envelope) Wipe() {
	e.APIKey = ""
	e.Token = ""
	if e.Creds != nil {
		*e.Creds = Creds{}
	}
}
