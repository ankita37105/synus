package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrKind classifies a model reply that completed at the transport level but
// is not a usable answer. KindNone is every other error.
type ErrKind int

const (
	KindNone ErrKind = iota
	// KindEmpty: the stream ended normally with no text and no tool calls.
	// Retryable (same model, then a fallback).
	KindEmpty
	// KindRefused: the model refused to answer. Not worth retrying on the same
	// model; a fallback may still answer.
	KindRefused
	// KindFiltered: a content filter or provider error cut the reply. A
	// different model may answer.
	KindFiltered
	// KindTruncatedReasoning: the output budget was used up (typically by
	// reasoning) before any text. Retry with a bigger budget / lower effort.
	KindTruncatedReasoning
)

func (k ErrKind) String() string {
	switch k {
	case KindEmpty:
		return "empty"
	case KindRefused:
		return "refused"
	case KindFiltered:
		return "filtered"
	case KindTruncatedReasoning:
		return "truncated_reasoning"
	}
	return ""
}

// KindOf returns the reply-failure kind of err (KindNone for other errors).
func KindOf(err error) ErrKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindNone
}

// validateReply checks a completed reply. finish is the provider's raw finish
// reason (content_filter, error, refusal, ...). It returns nil when the reply
// carries text or tool calls.
func (b *base_) validateReply(msg Message, finish string) *Error {
	if len(msg.ToolCalls) > 0 || strings.TrimSpace(msg.Content) != "" {
		return nil
	}
	mk := func(k ErrKind, format string, a ...any) *Error {
		e := b.errorf(0, format, a...)
		e.Kind = k
		return e
	}
	lf := strings.ToLower(finish)
	switch {
	case lf == "content_filter" || lf == "content_filtered" || lf == "safety" || lf == "blocked" || lf == "prohibited_content":
		return mk(KindFiltered, "%s: the reply was blocked by the provider's content filter", b.provider)
	case lf == "refusal" || strings.TrimSpace(msg.Refusal) != "":
		why := strings.TrimSpace(msg.Refusal)
		if why == "" {
			why = "the model declined to answer"
		}
		return mk(KindRefused, "%s: %s", b.provider, truncate(why, 300))
	case lf == "error":
		return mk(KindFiltered, "%s: the provider ended the reply with an error", b.provider)
	case msg.StopReason == StopLength:
		return mk(KindTruncatedReasoning, "%s: the output limit was reached before the model wrote an answer", b.provider)
	}
	return mk(KindEmpty, "%s: the model returned an empty reply", b.provider)
}

// IsReasoningModel reports whether the model name is a reasoning ("thinking")
// model: one that spends output tokens on hidden or streamed reasoning before
// the answer.
func IsReasoningModel(name string) bool {
	m := strings.ToLower(name)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimSuffix(m, ":free")
	switch {
	case isOSeries(m), strings.HasPrefix(m, "gpt-5"), strings.HasPrefix(m, "gpt-oss"):
		return true
	case strings.Contains(m, "deepseek-r1"), strings.Contains(m, "deepseek-reasoner"),
		strings.Contains(m, "thinking"), strings.HasPrefix(m, "qwq"), strings.Contains(m, "-r1"),
		strings.Contains(m, "magistral"), strings.Contains(m, "grok-4"), strings.Contains(m, "grok-3-mini"):
		return true
	case strings.HasPrefix(m, "gemini-2.5"), strings.HasPrefix(m, "gemini-3"):
		return true
	case strings.HasPrefix(m, "glm-4.5"), strings.HasPrefix(m, "glm-4.6"), strings.HasPrefix(m, "glm-4.7"), strings.HasPrefix(m, "glm-5"):
		return true
	case strings.HasPrefix(m, "kimi-k2-thinking"), strings.HasPrefix(m, "minimax-m"):
		return true
	}
	return false
}

// isOSeries matches OpenAI o1/o3/o4 style names (o1, o3-mini, o4-mini-high).
func isOSeries(m string) bool {
	if len(m) < 2 || m[0] != 'o' || m[1] < '1' || m[1] > '9' {
		return false
	}
	return len(m) == 2 || m[2] == '-' || m[2] == '.'
}

// acceptsReasoningEffort reports whether provider+model take a reasoning
// effort parameter on chat completions / responses.
func acceptsReasoningEffort(provider, model string) bool {
	m := strings.ToLower(model)
	switch provider {
	case "openai":
		if i := strings.LastIndex(m, "/"); i >= 0 {
			m = m[i+1:]
		}
		return isOSeries(m) || strings.HasPrefix(m, "gpt-5")
	case "openrouter":
		return IsReasoningModel(model)
	}
	return false
}

// UnsupportedParam reports whether err is a provider 400 complaining about an
// unsupported request parameter (such as reasoning_effort).
func UnsupportedParam(err error) bool {
	var e *Error
	if !errors.As(err, &e) || e.Status != 400 {
		return false
	}
	l := strings.ToLower(e.Message)
	if !strings.Contains(l, "reasoning") && !strings.Contains(l, "effort") {
		return false
	}
	return strings.Contains(l, "unsupported") || strings.Contains(l, "not supported") ||
		strings.Contains(l, "unknown parameter") || strings.Contains(l, "unrecognized") ||
		strings.Contains(l, "invalid parameter") || strings.Contains(l, "extra inputs")
}

// ReasoningCap is the output-token floor for reasoning models.
const reasoningFloor = 8192

// lenientString reads a JSON value that should be text: a string, or an array
// of content parts ({"type":"text","text":...} or bare strings). Anything else
// yields "".
func lenientString(raw json.RawMessage) string {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return ""
	}
	if raw[0] == '[' {
		var parts []json.RawMessage
		if json.Unmarshal(raw, &parts) != nil {
			return ""
		}
		var sb strings.Builder
		for _, p := range parts {
			if len(p) > 0 && p[0] == '"' {
				var s string
				if json.Unmarshal(p, &s) == nil {
					sb.WriteString(s)
				}
				continue
			}
			var o struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(p, &o) == nil && (o.Type == "" || o.Type == "text" || o.Type == "output_text" || o.Type == "summary_text") {
				sb.WriteString(o.Text)
			}
		}
		return sb.String()
	}
	if raw[0] == '{' {
		var o struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &o) == nil {
			return o.Text
		}
	}
	return ""
}

// lenientInt reads a JSON number that may be an int, float or numeric string.
func lenientInt(raw json.RawMessage) int {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return 0
	}
	var f float64
	if _, err := fmt.Sscanf(s, "%g", &f); err != nil {
		return 0
	}
	return int(f)
}

// LenientText extracts text from a chat "content" value that may be a string
// or an array of text parts.
func LenientText(raw json.RawMessage) string { return lenientString(raw) }
