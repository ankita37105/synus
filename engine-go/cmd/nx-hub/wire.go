package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/nexus/engine/internal/contracts"
	"github.com/nexus/engine/internal/embed"
	"github.com/nexus/engine/internal/gateway"
	"github.com/nexus/engine/internal/httpapi"
	"github.com/nexus/engine/internal/payments"
	"github.com/nexus/engine/internal/store"
	"github.com/nexus/engine/internal/subagent"
	syncpkg "github.com/nexus/engine/internal/sync"
)

// buildRouter assembles every nx-hub module into a single http.Handler and a
// cleanup function, following the seams declared in internal/contracts. The
// wiring order mirrors the dependency graph:
//
//	store   ← SQLite persistence (control.db + per-user vaults)
//	embed   ← local ONNX / hash embedder (no external API)
//	gateway ← metered BYOK / wholesale LLM proxy, backed by store
//	subagent← sub-agent DAG supervisor, driven by gateway
//	sync    ← websocket fan-out hub, replaying from store
//	httpapi ← REST + OpenAI-compatible gateway + ws upgrade + embedded panel
//
// It is deliberately allocation-light: one of each module, no background
// workers beyond what each module starts for itself, so the whole thing fits a
// 2 vCPU / 4 GB VPS.
func buildRouter(ctx context.Context, cfg Config) (http.Handler, func(), error) {
	_ = ctx // reserved for future construction that needs cancellation

	// ---- store ----
	masterKey, err := resolveMasterKey(cfg.MasterKey)
	if err != nil {
		return nil, nil, err
	}
	tokSecret, err := resolveTokenSecret(os.Getenv("NX_TOKEN_SECRET"))
	if err != nil {
		return nil, nil, err
	}
	st, err := store.New(cfg.DataDir, masterKey)
	if err != nil {
		return nil, nil, fmt.Errorf("wire: store: %w", err)
	}

	// cleanup is accumulated as we build so an error midway still releases the
	// resources opened so far.
	var closers []func()
	cleanup := func() {
		// Close in reverse construction order.
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	closers = append(closers, func() {
		if cerr := st.Close(); cerr != nil {
			log.Printf("wire: store close: %v", cerr)
		}
	})

	// ---- embedder ----
	// NX_MODEL_PATH points at an all-MiniLM-L6-v2 ONNX file (with vocab.txt
	// alongside). When unset or missing, embed.New returns the deterministic,
	// dependency-free hash embedder so the box boots with zero model download.
	emb, err := embed.New(os.Getenv("NX_MODEL_PATH"))
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("wire: embedder: %w", err)
	}
	// The ONNX backend owns a native session; release it if it exposes Close.
	if c, ok := emb.(interface{ Close() error }); ok {
		closers = append(closers, func() {
			if cerr := c.Close(); cerr != nil {
				log.Printf("wire: embedder close: %v", cerr)
			}
		})
	}

	// ---- gateway ----
	gw := gateway.New(st)

	// ---- sub-agent supervisor ----
	sup, err := subagent.New(gw, subagentCacheBytes())
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("wire: subagent: %w", err)
	}

	// ---- sync hub ----
	hub := syncpkg.New()

	// ---- http api ----
	// The hub is passed as both the websocket server (WS) and the live
	// publisher (Publish), so a freshly appended event fans out to connected
	// clients immediately while still being replayable from the vault log.
	// ---- payments (dormant unless configured) ----
	payProviders, payWarnings := payments.FromEnv(nil)
	for _, msg := range payWarnings {
		log.Printf("nx-hub: payments: %s", msg)
	}
	for _, p := range payProviders {
		log.Printf("nx-hub: payments: %s enabled (%s)", p.Name(), p.Currency())
	}

	orders, _ := st.(contracts.OrderStore) // *store.Store implements it

	handler := httpapi.New(httpapi.Deps{
		Store:       st,
		Gateway:     gw,
		Supervisor:  sup,
		Embedder:    emb,
		WS:          hub,
		TokenSecret: tokSecret,
		Publish:     hub.Publish,
		Orders:      orders,
		Payments:    payProviders,
	})

	return handler, cleanup, nil
}

// minSecretBytes is the minimum decoded length for NX_MASTER_KEY and
// NX_TOKEN_SECRET. Anything shorter is brute-forceable / below the AES-256 and
// HMAC-SHA256 key size, so the process refuses to start.
const minSecretBytes = 32

// decodeSecret turns a configured secret into raw bytes. A standard or raw
// base64 value is decoded; any other string is used verbatim as key material.
func decodeSecret(configured string) []byte {
	if raw, err := base64.StdEncoding.DecodeString(configured); err == nil && len(raw) > 0 {
		return raw
	}
	if raw, err := base64.RawStdEncoding.DecodeString(configured); err == nil && len(raw) > 0 {
		return raw
	}
	return []byte(configured)
}

// resolveMasterKey turns the configured master key into raw bytes for the
// store's AES-GCM sealing of API-key secrets. A standard or raw base64 value is
// decoded; any other string is used as key material verbatim. An empty or
// short (<32 bytes after decoding) key is fatal: without a strong key,
// previously sealed BYOK secrets are unprotected or undecryptable.
func resolveMasterKey(configured string) ([]byte, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return nil, fmt.Errorf("wire: NX_MASTER_KEY is required (base64 key used to seal API keys at rest)")
	}
	raw := decodeSecret(configured)
	if len(raw) < minSecretBytes {
		return nil, fmt.Errorf("wire: NX_MASTER_KEY must decode to at least %d bytes (got %d); generate one with: openssl rand -base64 32", minSecretBytes, len(raw))
	}
	return raw, nil
}

// resolveTokenSecret validates the secret used to sign session tokens. It is
// required and must decode (base64, or verbatim) to at least 32 bytes; a
// missing or weak secret would let tokens be forged or reset on every restart.
func resolveTokenSecret(configured string) ([]byte, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return nil, fmt.Errorf("wire: NX_TOKEN_SECRET is required (base64 secret, at least %d bytes, used to sign session tokens); generate one with: openssl rand -base64 32", minSecretBytes)
	}
	raw := decodeSecret(configured)
	if len(raw) < minSecretBytes {
		return nil, fmt.Errorf("wire: NX_TOKEN_SECRET must decode to at least %d bytes (got %d); generate one with: openssl rand -base64 32", minSecretBytes, len(raw))
	}
	return raw, nil
}

// subagentCacheBytes reads the optional blackboard cache cap (bytes) used to
// bound sub-agent output memory. A non-positive or unset value selects the
// supervisor's built-in default.
func subagentCacheBytes() int64 {
	v := strings.TrimSpace(os.Getenv("NX_SUBAGENT_CACHE_BYTES"))
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
