// Package gateway implements contracts.Gateway: a metered, OpenAI-compatible
// LLM proxy that routes a chat request to the right upstream provider using a
// key resolved from the store, streams response deltas back to the caller, and
// returns token usage + computed cost for billing.
//
// Revenue model: BYOK (the user's own provider key) or Nexus wholesale (the
// platform's key, env NX_WHOLESALE_KEY). Nothing in here proxies consumer
// subscriptions — only first-party provider APIs over plain net/http.
package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// WholesaleKeyEnv is the environment variable holding the platform's wholesale
// provider key, used when a resolved key is of kind "nexus".
const WholesaleKeyEnv = "NX_WHOLESALE_KEY"

// Output-token cap applied to every upstream call. A request's MaxTokens of 0
// uses DefaultMaxTokens; anything above MaxMaxTokens is clamped down so a
// single call can never run up an unbounded completion bill.
const (
	DefaultMaxTokens = 1024
	MaxMaxTokens     = 8192
)

// clampMaxTokens normalizes a requested output cap into [1, MaxMaxTokens],
// substituting DefaultMaxTokens for zero/negative values.
func clampMaxTokens(n int) int {
	if n <= 0 {
		return DefaultMaxTokens
	}
	if n > MaxMaxTokens {
		return MaxMaxTokens
	}
	return n
}

// gateway is the concrete contracts.Gateway implementation.
type gateway struct {
	store contracts.Store
	httpc *http.Client
}

// New constructs a Gateway backed by the given store.
//
// The HTTP client intentionally has no overall timeout: chat streams can run
// for minutes, so request lifetime is governed by the caller's context instead.
// Connection-level deadlines are bounded by the transport below.
func New(store contracts.Store) contracts.Gateway {
	return &gateway{
		store: store,
		httpc: &http.Client{
			Transport: &http.Transport{
				MaxIdleConns:          64,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 60 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
			},
		},
	}
}

// Chat resolves the upstream key for the request's model, dispatches to the
// matching provider transport, streams text deltas through onDelta, and returns
// a fully populated Usage record (tokens + cost in micro-USD).
//
// onDelta may be nil (useful for non-streaming callers that only want usage).
func (g *gateway) Chat(ctx context.Context, req contracts.ChatRequest, onDelta func(text string)) (contracts.Usage, error) {
	if onDelta == nil {
		onDelta = func(string) {}
	}
	if strings.TrimSpace(req.Model) == "" {
		return contracts.Usage{}, errors.New("gateway: empty model")
	}
	if len(req.Messages) == 0 {
		return contracts.Usage{}, errors.New("gateway: no messages")
	}

	provider := providerForModel(req.Model)

	key, err := g.store.ResolveKey(ctx, req.UserID, provider)
	if err != nil {
		return contracts.Usage{}, fmt.Errorf("gateway: resolve key for provider %q: %w", provider, err)
	}

	secret, err := secretFor(key)
	if err != nil {
		return contracts.Usage{}, err
	}

	maxTokens := clampMaxTokens(req.MaxTokens)

	var (
		inTok  int
		outTok int
	)
	switch provider {
	case providerAnthropic:
		inTok, outTok, err = g.chatAnthropic(ctx, req.Model, secret, req.Messages, maxTokens, onDelta)
	case providerOpenAI, providerOpenRouter:
		inTok, outTok, err = g.chatOpenAICompatible(ctx, provider, req.Model, secret, req.Messages, maxTokens, onDelta)
	default:
		err = fmt.Errorf("gateway: unsupported provider %q", provider)
	}
	if err != nil {
		return contracts.Usage{}, err
	}

	// BYOK: the user pays their provider directly, so Nexus bills nothing.
	// Token counts are still reported for analytics/limits.
	var cost int64
	if key.Kind != "byok" {
		cost = costMicroUSD(req.Model, inTok, outTok)
	}

	usage := contracts.Usage{
		ID:           newID(),
		UserID:       req.UserID,
		Model:        req.Model,
		InTok:        inTok,
		OutTok:       outTok,
		CostMicroUSD: cost,
		At:           time.Now().UTC(),
	}
	return usage, nil
}

// secretFor returns the concrete bearer secret to use for an upstream call.
//
//   - kind "nexus": the platform wholesale key from WholesaleKeyEnv.
//   - kind "byok":  the user's own key, carried in APIKey.EncSecret (already
//     decrypted by the store layer at resolve time).
func secretFor(key contracts.APIKey) (string, error) {
	switch key.Kind {
	case "nexus":
		s := strings.TrimSpace(os.Getenv(WholesaleKeyEnv))
		if s == "" {
			return "", fmt.Errorf("gateway: %s is not set; cannot use wholesale (nexus) key", WholesaleKeyEnv)
		}
		return s, nil
	case "byok":
		s := strings.TrimSpace(string(key.EncSecret))
		if s == "" {
			return "", errors.New("gateway: BYOK key secret is empty")
		}
		return s, nil
	default:
		return "", fmt.Errorf("gateway: unknown key kind %q", key.Kind)
	}
}

// Provider identifiers, matching contracts.APIKey.Provider values.
const (
	providerOpenAI     = "openai"
	providerAnthropic  = "anthropic"
	providerOpenRouter = "openrouter"
)

// ProviderForModel reports which upstream provider ("openai", "anthropic" or
// "openrouter") serves the given model id. Pure; safe for other packages.
func ProviderForModel(model string) string { return providerForModel(model) }

// providerForModel maps a model id to the provider that serves it.
//
// Heuristics (checked in order):
//   - a "/" in the id (e.g. "meta-llama/llama-3.1-70b") is the OpenRouter
//     namespaced form.
//   - "claude*" → Anthropic.
//   - "gpt*", "o1*", "o3*", "o4*", "chatgpt*", "text-embedding*" → OpenAI.
//   - anything else defaults to OpenAI's compatible surface.
func providerForModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "/"):
		return providerOpenRouter
	case strings.HasPrefix(m, "claude"):
		return providerAnthropic
	case strings.HasPrefix(m, "gpt"),
		strings.HasPrefix(m, "chatgpt"),
		strings.HasPrefix(m, "o1"),
		strings.HasPrefix(m, "o3"),
		strings.HasPrefix(m, "o4"),
		strings.HasPrefix(m, "text-embedding"):
		return providerOpenAI
	default:
		return providerOpenAI
	}
}

// newID returns a short random hex id for a Usage record.
func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// rand.Read failing is effectively impossible; fall back to a time id.
		return fmt.Sprintf("usg_%d", time.Now().UnixNano())
	}
	return "usg_" + hex.EncodeToString(b[:])
}
