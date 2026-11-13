// Package vault applies decrypted secrets to the local agent's files.
package vault

import (
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/synus/link/internal/envelope"
)

// CodeError is a short, fixed reason code that is safe to show to the user (it never
// carries secret data). Its Error() text is the code itself, so it survives the spool
// round trip as a plain string.
type CodeError string

func (e CodeError) Error() string { return string(e) }

// Reason codes returned for rejected model secrets.
const (
	CodeBaseURLMustBeHTTPS = CodeError("base_url_must_be_https")
	CodeBaseURLInvalid     = CodeError("base_url_invalid")
	CodeBaseURLRequired    = CodeError("base_url_required")
	CodeBaseURLCredentials = CodeError("base_url_has_credentials")
	CodeBaseURLQuery       = CodeError("base_url_has_query_or_fragment")
	CodeProviderUnknown    = CodeError("provider_unknown")
	CodeAPIKeyEmpty        = CodeError("api_key_empty")
)

var allCodes = map[string]bool{
	string(CodeBaseURLMustBeHTTPS): true, string(CodeBaseURLInvalid): true, string(CodeBaseURLRequired): true,
	string(CodeBaseURLCredentials): true, string(CodeBaseURLQuery): true, string(CodeProviderUnknown): true,
	string(CodeAPIKeyEmpty):       true,
	string(CodeConnectorsInvalid): true,
}

// PublicCode returns the reason code carried by err (directly, or as the whole text of an
// error that crossed the spool as a string).
func PublicCode(err error) (string, bool) {
	var ce CodeError
	if errors.As(err, &ce) {
		return string(ce), true
	}
	if err != nil && allCodes[err.Error()] {
		return err.Error(), true
	}
	return "", false
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ErrBadID is returned for secret ids outside ^[A-Za-z0-9_-]{1,64}$.
var ErrBadID = errors.New("invalid secret id")

func checkID(id string) error {
	if !envelope.ValidID(id) {
		return ErrBadID
	}
	return nil
}

// EnvVarName is the environment variable holding the key of a model secret:
// SYNUS_KEY_<HEX(id)>. Hex keeps the mapping 1:1 (ids "a-b", "a_b" and "A-B" no
// longer collide) and always yields a valid variable name.
func EnvVarName(secretID string) string {
	return "SYNUS_KEY_" + strings.ToUpper(hex.EncodeToString([]byte(secretID)))
}

// ProviderName is the provider name used in config.yaml and in run requests: synus-<hex(id)>.
func ProviderName(secretID string) string { return "synus-" + hex.EncodeToString([]byte(secretID)) }

// KnownBaseURLs maps well-known providers to their official OpenAI-compatible endpoints.
var KnownBaseURLs = map[string]string{
	"openai":     "https://api.openai.com/v1",
	"anthropic":  "https://api.anthropic.com/v1",
	"openrouter": "https://openrouter.ai/api/v1",
	"google":     "https://generativelanguage.googleapis.com/v1beta/openai",
	"xai":        "https://api.x.ai/v1",
	"groq":       "https://api.groq.com/openai/v1",
	"deepseek":   "https://api.deepseek.com/v1",
	"mistral":    "https://api.mistral.ai/v1",
}

// ResolveBaseURL picks the endpoint for a model secret. Both arguments must come from
// the sealed envelope (never from hub-supplied frame metadata). Known providers use
// their official endpoint unless the envelope carries a base_url; "custom" requires one.
// Any base_url must be https (http only for custom providers on loopback hosts) without embedded credentials.
func ResolveBaseURL(provider, baseURL string) (string, error) {
	baseURL = strings.TrimSpace(baseURL)
	known, isKnown := KnownBaseURLs[provider]
	switch {
	case isKnown && baseURL == "":
		return known, nil
	case (provider == "custom" || provider == HubProviderKind) && baseURL == "":
		return "", CodeBaseURLRequired
	case !isKnown && provider != "custom" && provider != HubProviderKind:
		return "", CodeProviderUnknown
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return "", CodeBaseURLInvalid
	}
	// https everywhere; plain http only for a custom provider on a loopback host
	// (local Ollama / LM Studio on the node itself).
	if u.Scheme != "https" && !(u.Scheme == "http" && (provider == "custom" || provider == HubProviderKind) && isLoopbackHost(u.Hostname())) {
		return "", CodeBaseURLMustBeHTTPS
	}
	if u.User != nil {
		return "", CodeBaseURLCredentials
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", CodeBaseURLQuery
	}
	return strings.TrimRight(baseURL, "/"), nil
}

// ProviderRef is the provider string to send per run: Hermes addresses keyed
// providers: entries as custom:<name>.
func ProviderRef(secretID string) string { return "custom:" + ProviderName(secretID) }
