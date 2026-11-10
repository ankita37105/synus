package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/nexus/engine/internal/contracts"
)

// Upstream base URLs for the OpenAI-compatible providers.
const (
	openAIBaseURL     = "https://api.openai.com"
	openRouterBaseURL = "https://openrouter.ai/api"
)

// openAIMessage is a single chat message in the OpenAI wire format.
type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// openAIRequest is the subset of the /v1/chat/completions body we emit.
type openAIRequest struct {
	Model         string          `json:"model"`
	Messages      []openAIMessage `json:"messages"`
	Stream        bool            `json:"stream"`
	StreamOptions *streamOptions  `json:"stream_options,omitempty"`
	// Exactly one of these is set: OpenAI's o-series reasoning models reject
	// max_tokens and require max_completion_tokens instead.
	MaxTokens           int `json:"max_tokens,omitempty"`
	MaxCompletionTokens int `json:"max_completion_tokens,omitempty"`
}

// isOSeries reports whether a model id is an OpenAI o-series reasoning model
// ("o1", "o3-mini", "o4-mini", ...), optionally "openai/"-namespaced.
func isOSeries(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	m = strings.TrimPrefix(m, "openai/")
	return len(m) >= 2 && m[0] == 'o' && m[1] >= '0' && m[1] <= '9'
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// openAIChunk is one streamed SSE data object from /v1/chat/completions.
type openAIChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// chatOpenAICompatible streams a completion from an OpenAI-compatible provider
// (OpenAI itself or OpenRouter) and returns input/output token counts.
func (g *gateway) chatOpenAICompatible(
	ctx context.Context,
	provider, model, secret string,
	msgs []contracts.Message,
	maxTokens int,
	onDelta func(string),
) (inTok, outTok int, err error) {

	base := openAIBaseURL
	if provider == providerOpenRouter {
		base = openRouterBaseURL
	}

	reqBody := openAIRequest{
		Model:         model,
		Messages:      toOpenAIMessages(msgs),
		Stream:        true,
		StreamOptions: &streamOptions{IncludeUsage: true},
	}
	if provider == providerOpenAI && isOSeries(model) {
		reqBody.MaxCompletionTokens = maxTokens
	} else {
		reqBody.MaxTokens = maxTokens
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return 0, 0, fmt.Errorf("gateway: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return 0, 0, fmt.Errorf("gateway: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+secret)
	if provider == providerOpenRouter {
		// OpenRouter asks callers to identify themselves; harmless if ignored.
		httpReq.Header.Set("HTTP-Referer", "https://nexus.app")
		httpReq.Header.Set("X-Title", "Nexus")
	}

	resp, err := g.httpc.Do(httpReq)
	if err != nil {
		return 0, 0, fmt.Errorf("gateway: %s request: %w", provider, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, 0, upstreamError(provider, resp)
	}

	var out strings.Builder
	var usageIn, usageOut int
	haveUsage := false

	perr := scanSSE(resp.Body, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		var chunk openAIChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			// Tolerate a malformed keep-alive object rather than killing the stream.
			return nil
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" {
				out.WriteString(c.Delta.Content)
				onDelta(c.Delta.Content)
			}
		}
		if chunk.Usage != nil {
			usageIn = chunk.Usage.PromptTokens
			usageOut = chunk.Usage.CompletionTokens
			haveUsage = true
		}
		return nil
	})
	if perr != nil {
		return 0, 0, fmt.Errorf("gateway: read %s stream: %w", provider, perr)
	}

	if haveUsage {
		return usageIn, usageOut, nil
	}
	// Provider didn't return usage with the stream; fall back to an estimate.
	return estimateMessagesTokens(msgs), estimateTokens(out.String()), nil
}

// toOpenAIMessages converts contract messages to the OpenAI wire format,
// normalizing internal roles (e.g. "subagent") to "assistant".
func toOpenAIMessages(msgs []contracts.Message) []openAIMessage {
	out := make([]openAIMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, openAIMessage{Role: normalizeRole(m.Role), Content: m.Content})
	}
	return out
}

// normalizeRole maps internal roles onto the roles upstream providers accept.
func normalizeRole(role string) string {
	switch role {
	case "user", "assistant", "system":
		return role
	case "subagent":
		return "assistant"
	default:
		return "user"
	}
}

// upstreamError builds an error from a non-2xx upstream response, including a
// bounded snippet of the body for diagnostics.
func upstreamError(provider string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	snippet := strings.TrimSpace(string(body))
	if snippet == "" {
		snippet = resp.Status
	}
	return fmt.Errorf("gateway: %s upstream returned %d: %s", provider, resp.StatusCode, snippet)
}
