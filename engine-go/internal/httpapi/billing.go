package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/nexus/engine/internal/contracts"
	"github.com/nexus/engine/internal/store"
)

// nexusProvider is the provider slug under which the account's virtual
// "sk-nexus-" key is stored (kind=nexus). It does not correspond to any
// upstream LLM provider, so it never collides with BYOK key resolution done by
// the gateway (which resolves by the model's real provider prefix).
const nexusProvider = "nexus"

// ---- virtual key (sk-nexus-...) ----

type virtualKeyView struct {
	Key       string `json:"key,omitempty"` // full secret: returned ONCE on rotate
	Last4     string `json:"last4"`
	CreatedAt int64  `json:"created_at,omitempty"`
}

// newVirtualKeySecret mints an unguessable sk-nexus- key.
func newVirtualKeySecret() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "sk-nexus-" + base64.RawURLEncoding.EncodeToString(b), nil
}

func last4(s string) string {
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

// handleGetVirtualKey returns the account's virtual key, masked (last4 only). It
// resolves the stored nexus key; absence yields 404 so the panel shows the
// "generate" state. The plaintext is never returned here.
func (s *server) handleGetVirtualKey(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	key, err := s.deps.Store.ResolveKey(r.Context(), userID, nexusProvider)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "no virtual key")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not read virtual key")
		return
	}
	// created_at is not surfaced by the store's key read path; the panel treats
	// a present last4 as proof the key exists, so 0 is fine here.
	writeJSON(w, http.StatusOK, virtualKeyView{Last4: last4(string(key.EncSecret))})
}

// handleRotateVirtualKey generates a fresh virtual key (or rotates the existing
// one) and returns the plaintext exactly once. Old nexus keys are deleted first
// so the account always has a single canonical virtual key — the store's SaveKey
// inserts a new row (ON CONFLICT is by id, not by provider), so we prune here.
func (s *server) handleRotateVirtualKey(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())

	// Prune any prior nexus keys so rotation does not accumulate rows.
	if existing, err := s.deps.Store.ListKeys(r.Context(), userID); err == nil {
		for _, k := range existing {
			if k.Provider == nexusProvider {
				_ = s.deps.Store.DeleteKey(r.Context(), userID, k.ID)
			}
		}
	}

	secret, err := newVirtualKeySecret()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not generate key")
		return
	}
	key := contracts.APIKey{
		ID:        randomID("key"),
		UserID:    userID,
		Kind:      "nexus",
		Provider:  nexusProvider,
		EncSecret: []byte(secret), // encryption-at-rest is the store's concern
	}
	if err := s.deps.Store.SaveKey(r.Context(), key); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save key")
		return
	}
	writeJSON(w, http.StatusCreated, virtualKeyView{
		Key:       secret,
		Last4:     last4(secret),
		CreatedAt: time.Now().Unix(),
	})
}

// ---- checkout (credit packs / passes) ----

type checkoutRequest struct {
	ProductID string `json:"product_id"`
	Gateway   string `json:"gateway"`
	// AmountMicroUSD is an optional explicit top-up amount, used when no
	// product_id is given. Ignored when product_id resolves to a known pack.
	AmountMicroUSD int64 `json:"amount_microusd,omitempty"`
}

// devFreeCreditsEnv enables immediate (unpaid) crediting from checkout. It is
// for LOCAL DEVELOPMENT ONLY and must never be set in production.
const devFreeCreditsEnv = "NX_DEV_FREE_CREDITS"

// devFreeCreditCapMicroUSD caps a single dev-mode grant ($100), so even a
// misconfigured deployment with the flag set cannot mint unbounded credit.
const devFreeCreditCapMicroUSD int64 = 100_000_000

func devFreeCreditsEnabled() bool { return os.Getenv(devFreeCreditsEnv) == "1" }
