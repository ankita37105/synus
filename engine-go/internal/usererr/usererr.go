// Package usererr decides what error text the browser may see. Model and
// provider failures (rate limit, quota, 429/5xx, concurrency limit, parameter
// rejection, empty reply...) are never shown raw: the wire layer swaps them for
// a calm sentence. Raw text is not exposed to any client (it stays in the
// store and the hub log), which is the simplest safe option.
package usererr

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Calm sentences shown instead of a model/provider error.
const (
	// ModelBusyAuto is for chats on the Auto model: the hub fails over.
	ModelBusyAuto = "The model service was busy, so this didn't finish. Synus will try another model — or say “retry”."
	// ModelBusy is for a pinned model.
	ModelBusy = "The model service was busy. Try again or pick another model."
	// ModelBusyNeutral is used where the model choice is not known (stored
	// tasks keep the model that ran, not whether it was Auto).
	ModelBusyNeutral = "The model service was busy, so this didn't finish. Say “retry” and Synus will pick it up — on another model if needed."
)

// Safe returns msg unchanged unless it is a model/provider failure, in which
// case it returns the calm sentence for the chat's mode.
func Safe(msg string, auto bool) string {
	if !ModelFailure(msg) {
		return msg
	}
	if auto {
		return ModelBusyAuto
	}
	return ModelBusy
}

// SafeNeutral is Safe for callers that do not know whether the run was Auto.
func SafeNeutral(msg string) string {
	if !ModelFailure(msg) {
		return msg
	}
	return ModelBusyNeutral
}

// recoverExcluded: errors that are never the model's fault, even when they
// also look like a provider failure (a stop, a dead server, a spent cap).
var recoverExcluded = []string{"stopped", "cancel", "offline", "chat was deleted", "could not save",
	"no model key", "choose a model", "budget", "spending limit", "suspended",
	"daily model limit", "switched model"}

// recoverStrong: substrings (lower case) that identify a model or provider
// failure by themselves (provider vocabulary a shell or an app does not use).
var recoverStrong = []string{
	// rate limit, quota
	"rate limit", "rate-limit", "rate_limit", "ratelimit", "quota", "too many requests",
	"request limit", "usage limit", "limit reached", "resource_exhausted", "resource exhausted",
	"concurrency limit", "concurrent request",
	// overload and gateways of the provider
	"overloaded", "bad gateway", "gateway timeout",
	// empty or broken reply (Hermes: "<label> didn't answer after N attempts")
	"empty response", "empty reply", "empty or broken", "didn't answer", "did not answer", "invalid response",
	// provider 400/422 about the model or its parameters
	"chat_template_kwargs", "reasoning_effort", "unsupported parameter", "unsupported value",
	"unknown parameter", "unrecognized request argument", "model not found", "model_not_found",
	"model does not exist", "isn't available on", "context length", "context_length", "context window",
	"maximum context", "max_tokens", "max_completion_tokens",
	// transport cut mid-reply
	"connection reset", "connection aborted", "unexpected eof", "econnreset", "stream closed",
	"stream dropped", "stream ended",
	// the provider's content filter
	"content filter", "content_filter", "content policy", "content_policy", "usage policy", "safety filter",
	"safety system", "refused this request",
	// the label Hermes and the hub use for the Auto route
	"your model keys",
}

// recoverWeak: generic words that also appear in tool and shell failures
// ("command timed out", "app unavailable"). They count only next to a
// model/provider phrase (recoverModelCtxRE).
var recoverWeak = []string{
	"server error", "internal error", "internal server", "unavailable", "timeout", "timed out", "deadline",
	"temporarily", "upstream", "service error", "no content", "no response", "returned nothing",
	"reasoning", "effort", "thinking", "moderation",
	"connection refused", "connection closed", "connection error", "broken pipe", "tls handshake", "no such host",
}

var (
	// recoverModelCtxRE: the message names the model or its provider.
	recoverModelCtxRE = regexp.MustCompile(`\b(models?|providers?|llm|openai|anthropic|openrouter|gemini|deepseek|mistral|groq|xai|synus|ai service|rate-limited)\b`)
	// recoverHTTPRE: the hub/Hermes status form "HTTP 429: ..." / "HTTP 503 ..." at the start.
	recoverHTTPRE = regexp.MustCompile(`^http[ /]?(429|50[0-9]|52[0-9]|53[0-9])\b`)
	// recoverStatusRE: an HTTP 429 or 5xx status as a whole number (needs the model context).
	recoverStatusRE = regexp.MustCompile(`\b(429|50[0-9]|52[0-9]|53[0-9])\b`)
	recoverEOFRE    = regexp.MustCompile(`\beof\b`)
	// recoverTooBigRE: "too long"/"too large" about the prompt, not a name or a file.
	recoverTooBigRE = regexp.MustCompile(`(too long|too large|too big|exceed).*(context|token|prompt|conversation|input)|(context|token|prompt|conversation|input).*(too long|too large|too big|exceed)`)
)


// ModelFailure is the one definition of "this error came from the model or its
// provider" (rate limit, quota, 429/5xx, concurrency limit, parameter
// rejection, empty reply, overload). Auto recovery and the daily brief share it.
func ModelFailure(msg string) bool {
	m := strings.ToLower(strings.TrimSpace(msg))
	if m == "" {
		return false
	}
	for _, p := range recoverExcluded {
		if strings.Contains(m, p) {
			return false
		}
	}
	for _, p := range recoverStrong {
		if strings.Contains(m, p) {
			return true
		}
	}
	if m == "eof" || recoverHTTPRE.MatchString(m) {
		return true
	}
	if !recoverModelCtxRE.MatchString(m) {
		return false
	}
	for _, p := range recoverWeak {
		if strings.Contains(m, p) {
			return true
		}
	}
	return recoverStatusRE.MatchString(m) || recoverEOFRE.MatchString(m) || recoverTooBigRE.MatchString(m)
}


// ScrubErrorField rewrites m["error"] in place when it is a string holding a
// model/provider failure. Returns true when it changed anything.
func ScrubErrorField(m map[string]json.RawMessage) bool {
	raw, ok := m["error"]
	if !ok {
		return false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || !ModelFailure(s) {
		return false
	}
	b, _ := json.Marshal(ModelBusyNeutral)
	m["error"] = b
	return true
}

// ScrubAgentFields applies ScrubErrorField to an agent object or agent event
// payload: the top level ("error", agent_finished) and the nested "agent"
// (agent_spawned) and "patch" (agent_updated) objects.
func ScrubAgentFields(m map[string]json.RawMessage) {
	ScrubErrorField(m)
	for _, k := range []string{"agent", "patch"} {
		raw, ok := m[k]
		if !ok {
			continue
		}
		var sub map[string]json.RawMessage
		if json.Unmarshal(raw, &sub) != nil || sub == nil {
			continue
		}
		if ScrubErrorField(sub) {
			if b, err := json.Marshal(sub); err == nil {
				m[k] = b
			}
		}
	}
}
