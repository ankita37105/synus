// Package llm is the hub's model gateway: one streaming interface over the
// OpenAI chat, OpenAI responses and Anthropic messages wire styles.
package llm

import (
	"context"
	"encoding/json"
	"net/http"
)

// Message is one conversation turn. Role is system|user|assistant|tool.
// Tool results use Role "tool" with ToolCallID (and optional Name).
type Message struct {
	Role       string
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
	Name       string
	// Parts, when set on a user message, are its content (text and images) and
	// replace Content on the wire. Text-only messages leave it nil.
	Parts []Part
	// StopReason is why the model stopped, normalised across providers
	// (StopEnd, StopLength, StopToolCalls, or the provider's own reason).
	// Set on replies from Stream; ignored on the wire.
	StopReason string
	// Reasoning is the model's visible thinking text, and Refusal its refusal
	// text, when the provider streamed them. Set on replies from Stream; never
	// sent back and never the answer.
	Reasoning string
	Refusal   string
}

// Normalised stop reasons.
const (
	StopEnd       = "stop"       // the model finished
	StopLength    = "length"     // cut off by the output token limit
	StopToolCalls = "tool_calls" // the model wants tools run
	StopPause     = "pause_turn" // the provider paused a long turn; continue it
)

// Truncated reports whether the reply was cut off by the output token limit.
func (m Message) Truncated() bool { return m.StopReason == StopLength || m.StopReason == StopPause }

// ToolCall is a model request to call a tool. Arguments is always a JSON
// object. When the model sent arguments that were not a valid JSON object
// (for example a truncated stream), Arguments is {} and ArgsError says why;
// callers should answer such a call with an error tool result instead of
// running it.
type ToolCall struct {
	ID, Name  string
	Arguments json.RawMessage
	ArgsError string
}

// Tool describes a callable tool; Parameters is a JSON Schema object.
type Tool struct {
	Name, Description string
	Parameters        json.RawMessage
}

// Request is a model call.
type Request struct {
	Model       string
	Messages    []Message
	Tools       []Tool
	MaxTokens   int
	Temperature *float64
	// ReasoningEffort (low|medium|high) is sent to reasoning models that accept
	// it (OpenAI o-series and gpt-5, OpenRouter). Empty means provider default.
	ReasoningEffort string
}

// Delta is an incremental streaming update. ToolCalls are only emitted
// complete (arguments fully assembled), typically right before Done.
type Delta struct {
	Text string
	// Thinking is a chunk of the model's reasoning, streamed for display only.
	Thinking  string
	ToolCalls []ToolCall
	Done      bool
	Usage     *Usage
}

// Usage is token accounting (zero when the provider does not report it).
type Usage struct{ InputTokens, OutputTokens int }

// Client talks to one provider with one key.
type Client interface {
	Stream(ctx context.Context, req Request, onDelta func(Delta) error) (Message, Usage, error)
	ListModels(ctx context.Context) ([]string, error)
}

// Config selects and configures an adapter.
type Config struct {
	Provider     string
	APIStyle     string // openai_chat | openai_responses | anthropic_messages; defaulted by provider
	BaseURL      string // defaulted by provider; required for custom
	APIKey       string
	ExtraHeaders map[string]string
	HTTPClient   *http.Client
}
