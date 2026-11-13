// Package hubkeys stores user model API keys on the hub (envelope-encrypted)
// and turns them into llm.Clients for the hub agent. Plaintext keys only ever
// live in memory for the duration of a request.
package hubkeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

// Errors returned by the resolver.
var (
	ErrNotHubSecret = errors.New("hubkeys: secret is not a hub-stored model key")
	ErrNoModel      = errors.New("hubkeys: no model configured for this key; set a default model")
	ErrNoStore      = errors.New("hubkeys: store does not support hub-stored keys")
)

// Resolver is what the hub agent uses.
type Resolver interface {
	// Client returns a client for the user's hub-stored model key and the model
	// to use (the key's default_model, or a provider fallback).
	Client(ctx context.Context, userID, secretID string) (llm.Client, string, error)
	// Default returns the user's preferred (oldest) hub-stored model key.
	Default(ctx context.Context, userID string) (secretID string, ok bool, err error)
}

// Revealer is implemented by the service returned from New: it decrypts a
// user's hub-stored model key for non-chat uses (e.g. audio transcription).
// The plaintext must not be stored or logged by the caller.
type Revealer interface {
	Reveal(ctx context.Context, userID, secretID string) (Meta, string, error)
}

// Service is the Resolver plus what the HTTP API needs.
type Service interface {
	Resolver
	// Put encrypts and stores (or replaces) the key for one of the user's secrets.
	Put(ctx context.Context, userID, secretID, value string) error
	// Models lists model ids for the key (live, cached for a few minutes).
	Models(ctx context.Context, userID, secretID string) ([]string, error)
	// Forget drops cached state for a secret (after update/delete).
	Forget(secretID string)
}

// Meta is the non-secret metadata of a model secret.
type Meta struct {
	Storage      string            `json:"storage,omitempty"`
	Provider     string            `json:"provider,omitempty"`
	APIStyle     string            `json:"api_style,omitempty"`
	BaseURL      string            `json:"base_url,omitempty"`
	DefaultModel string            `json:"default_model,omitempty"`
	ExtraHeaders map[string]string `json:"extra_headers,omitempty"`
}

// ParseMeta decodes meta, tolerating empty input. Storage defaults to "node".
func ParseMeta(raw json.RawMessage) Meta {
	var m Meta
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	if m.Storage == "" {
		m.Storage = "node"
	}
	return m
}

type vault struct {
	st     contracts.Store
	blobs  contracts.HubSecretStore
	crypto Crypter

	mu    sync.Mutex
	cache map[cacheKey]cachedModels
	gen   map[string]uint64 // per secret id; Forget bumps it
	now   func() time.Time
}

// cacheKey scopes cached model lists to the owner as well as the secret.
type cacheKey struct{ user, secret string }

type cachedModels struct {
	at     time.Time
	models []string
	err    error // a cached failure (kept for modelsFailTTL)
}

const (
	modelsTTL     = 5 * time.Minute
	modelsFailTTL = time.Minute
	maxCached     = 4096
)

// New builds the service from the store (which must implement
// contracts.HubSecretStore) and the hub master key.
func New(st contracts.Store, masterKey []byte) (Service, error) {
	blobs, ok := st.(contracts.HubSecretStore)
	if !ok {
		return nil, ErrNoStore
	}
	if len(masterKey) < 16 {
		return nil, errors.New("hubkeys: master key too short")
	}
	return buildVault(st, blobs, legacyCrypter{master: append([]byte(nil), masterKey...)}), nil
}

// NewWithCrypter builds the service on a key custodian (keyd): this process
// holds no key; every model key is wrapped and unwrapped by keyd, and blobs in
// the old format are re-encrypted lazily.
func NewWithCrypter(st contracts.Store, c Crypter) (Service, error) {
	blobs, ok := st.(contracts.HubSecretStore)
	if !ok {
		return nil, ErrNoStore
	}
	if c == nil {
		return nil, errors.New("hubkeys: nil crypter")
	}
	return buildVault(st, blobs, c), nil
}

func buildVault(st contracts.Store, blobs contracts.HubSecretStore, c Crypter) *vault {
	return &vault{st: st, blobs: blobs, crypto: c,
		cache: map[cacheKey]cachedModels{}, gen: map[string]uint64{}, now: time.Now}
}

func (v *vault) Put(ctx context.Context, userID, secretID, value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("hubkeys: empty key")
	}
	blob, err := v.crypto.Wrap(ctx, userID, PurposeHubKey, secretID, []byte(value), nil)
	if err != nil {
		return err
	}
	// Forget after the write too: a list that started with the old key while
	// the blob was being replaced must not be cached under the new one.
	v.Forget(secretID)
	err = v.blobs.PutHubSecret(ctx, userID, secretID, blob)
	v.Forget(secretID)
	return err
}

// Forget drops every cached list for secretID and bumps its generation, so a
// ListModels that started before (with the old key or meta) cannot store its
// result afterwards.
func (v *vault) Forget(secretID string) {
	v.mu.Lock()
	v.gen[secretID]++
	for k := range v.cache {
		if k.secret == secretID {
			delete(v.cache, k)
		}
	}
	v.mu.Unlock()
}

func (v *vault) load(ctx context.Context, userID, secretID string) (Meta, string, error) {
	sec, err := v.st.GetSecret(ctx, userID, secretID)
	if err != nil {
		return Meta{}, "", err
	}
	m := ParseMeta(sec.Meta)
	if sec.Kind != "model" || m.Storage != "hub" {
		return Meta{}, "", ErrNotHubSecret
	}
	blob, err := v.blobs.GetHubSecret(ctx, userID, secretID)
	if err != nil {
		return Meta{}, "", err
	}
	key, upgrade, err := v.crypto.Unwrap(ctx, userID, PurposeHubKey, secretID, blob)
	if err != nil {
		// Deliberately generic: do not hint at why decryption failed.
		return Meta{}, "", errors.New("hubkeys: could not decrypt the stored key; re-enter it")
	}
	if upgrade != nil {
		v.storeUpgrade(ctx, userID, secretID, blob, upgrade)
	}
	return m, string(key), nil
}

// Reveal returns the secret's metadata and plaintext key. The lookup is scoped
// to userID, so another user's secret yields an error.
func (v *vault) Reveal(ctx context.Context, userID, secretID string) (Meta, string, error) {
	return v.load(ctx, userID, secretID)
}

func (v *vault) client(ctx context.Context, userID, secretID string) (llm.Client, Meta, error) {
	m, key, err := v.load(ctx, userID, secretID)
	if err != nil {
		return nil, m, err
	}
	c, err := llm.New(llm.Config{Provider: m.Provider, APIStyle: m.APIStyle, BaseURL: m.BaseURL,
		APIKey: key, ExtraHeaders: m.ExtraHeaders})
	if err != nil {
		return nil, m, fmt.Errorf("hubkeys: %w", err)
	}
	return c, m, nil
}

func (v *vault) Client(ctx context.Context, userID, secretID string) (llm.Client, string, error) {
	c, m, err := v.client(ctx, userID, secretID)
	if err != nil {
		return nil, "", err
	}
	model := m.DefaultModel
	if model == "" {
		model = llm.DefaultModel(m.Provider)
	}
	if model == "" {
		return nil, "", ErrNoModel
	}
	return c, model, nil
}

func (v *vault) Default(ctx context.Context, userID string) (string, bool, error) {
	secs, err := v.st.ListSecrets(ctx, userID)
	if err != nil {
		return "", false, err
	}
	for _, s := range secs {
		if s.Kind == "model" && ParseMeta(s.Meta).Storage == "hub" {
			return s.ID, true, nil
		}
	}
	return "", false, nil
}

func (v *vault) Models(ctx context.Context, userID, secretID string) ([]string, error) {
	key := cacheKey{userID, secretID}
	v.mu.Lock()
	gen := v.gen[secretID]
	if c, ok := v.cache[key]; ok {
		ttl := modelsTTL
		if c.err != nil {
			ttl = modelsFailTTL
		}
		if v.now().Sub(c.at) < ttl {
			v.mu.Unlock()
			if c.err != nil {
				return nil, c.err
			}
			return append([]string(nil), c.models...), nil
		}
		delete(v.cache, key)
	}
	v.mu.Unlock()
	// client checks ownership (GetSecret is scoped to userID) before any
	// provider call; its errors are cheap and not cached.
	c, _, err := v.client(ctx, userID, secretID)
	if err != nil {
		return nil, err
	}
	models, err := c.ListModels(ctx)
	if err != nil && errors.Is(err, context.Canceled) {
		return nil, err // the caller went away: says nothing about the key
	}
	v.mu.Lock()
	if v.gen[secretID] == gen {
		if len(v.cache) >= maxCached {
			v.sweepLocked()
		}
		v.cache[key] = cachedModels{at: v.now(), models: models, err: err}
	}
	v.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return append([]string(nil), models...), nil
}

// sweepLocked drops expired entries, and everything if still too full.
func (v *vault) sweepLocked() {
	now := v.now()
	for k, c := range v.cache {
		if now.Sub(c.at) >= modelsTTL || (c.err != nil && now.Sub(c.at) >= modelsFailTTL) {
			delete(v.cache, k)
		}
	}
	if len(v.cache) >= maxCached {
		v.cache = map[cacheKey]cachedModels{}
	}
}

// ClientBuilder is implemented by the service from New: ClientOnly builds the
// client for a hub-stored key without requiring a default model (pool members
// name their own model).
type ClientBuilder interface {
	ClientOnly(ctx context.Context, userID, secretID string) (llm.Client, error)
}

// ClientFor returns a client for the user's hub-stored key, preferring
// ClientOnly when r supports it, and tolerating a key with no default model.
func ClientFor(ctx context.Context, r Resolver, userID, secretID string) (llm.Client, error) {
	if cb, ok := r.(ClientBuilder); ok {
		return cb.ClientOnly(ctx, userID, secretID)
	}
	c, _, err := r.Client(ctx, userID, secretID)
	if c == nil && err == nil {
		err = ErrNoModel
	}
	return c, err
}

func (v *vault) ClientOnly(ctx context.Context, userID, secretID string) (llm.Client, error) {
	c, _, err := v.client(ctx, userID, secretID)
	return c, err
}
