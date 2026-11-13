package hubkeys

import (
	"errors"
	"strings"

	"github.com/synus/hub/internal/llm"
)

// Endpoint is where a hub-stored key's provider lives: the validated base URL
// (no trailing slash) and the wire style the provider speaks. The hub LLM proxy
// uses it to forward a request as-is when the node asks for that same style.
func Endpoint(m Meta) (baseURL, style string, err error) {
	prov := strings.ToLower(strings.TrimSpace(m.Provider))
	if !llm.KnownProvider(prov) {
		return "", "", errors.New("hubkeys: unknown provider")
	}
	style = m.APIStyle
	if style == "" {
		style = llm.DefaultStyle(prov)
	}
	if !llm.ValidStyle(style) {
		return "", "", errors.New("hubkeys: unknown api_style")
	}
	raw := strings.TrimSpace(m.BaseURL)
	if raw == "" {
		raw = llm.DefaultBaseURL(prov)
	}
	if raw == "" {
		return "", "", errors.New("hubkeys: base_url is required for a custom provider")
	}
	baseURL, err = llm.ValidateBaseURL(raw)
	if err != nil {
		return "", "", err
	}
	return baseURL, style, nil
}

// ModelOrDefault is the key's default model, or the provider's fallback.
func ModelOrDefault(m Meta) string {
	if m.DefaultModel != "" {
		return m.DefaultModel
	}
	return llm.DefaultModel(strings.ToLower(strings.TrimSpace(m.Provider)))
}

// NewClient builds an llm.Client for an already-revealed key (translation path).
func NewClient(m Meta, key string) (llm.Client, error) {
	return llm.New(llm.Config{Provider: m.Provider, APIStyle: m.APIStyle, BaseURL: m.BaseURL,
		APIKey: key, ExtraHeaders: m.ExtraHeaders})
}
