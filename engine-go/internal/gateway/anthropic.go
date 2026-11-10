package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/nexus/engine/internal/contracts"
)

const (
	anthropicBaseURL    = "https://api.anthropic.com"
	anthropicAPIVersion = "2023-06-01"
)

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	MaxTokens int                `json:"max_tokens"`
	Stream    bool               `json:"stream"`
}

// anthropicStreamData is the union of the SSE data objects we care about across
// Anthropic's message stream event types.
type anthropicStreamData struct {
	Type    string `json:"type"`
	Message struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Delta struct {
		Text string `json:"text"` // content_block_delta
	} `json:"delta"`
	Usage struct {
		OutputTokens int `json:"output_tokens"` // message_delta
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// chatAnthropic streams a completion from Anthropic's /v1/messages API and
// returns input/output token counts (taken from the stream's usage events).
func (g *gateway) chatAnthropic(
	ctx context.Context,
	model, secret string,
	msgs []contracts.Message,
	maxTokens int,
	onDelta func(string),
) (inTok, outTok int, err error) {

	system, conv := splitSystem(msgs)

	reqBody := anthropicRequest{
		Model:     model,
		System:    system,
		Messages:  conv,
		MaxTokens: maxTokens,
		Stream:    true,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return 0, 0, fmt.Errorf("gateway: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicBaseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return 0, 0, fmt.Errorf("gateway: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("x-api-key", secret)
	httpReq.Header.Set("anthropic-version", anthropicAPIVersion)

	resp, err := g.httpc.Do(httpReq)
	if err != nil {
		return 0, 0, fmt.Errorf("gateway: anthropic request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, 0, upstreamError(providerAnthropic, resp)
	}

	var out strings.Builder
	var streamErr error

	perr := scanSSE(resp.Body, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			return nil
		}
		var d anthropicStreamData
		if err := json.Unmarshal([]byte(data), &d); err != nil {
			return nil
		}
		switch d.Type {
		case "message_start":
			inTok = d.Message.Usage.InputTokens
			// Anthropic seeds output_tokens here too (usually 1-ish).
			if d.Message.Usage.OutputTokens > 0 {
				outTok = d.Message.Usage.OutputTokens
			}
		case "content_block_delta":
			if d.Delta.Text != "" {
				out.WriteString(d.Delta.Text)
				onDelta(d.Delta.Text)
			}
		case "message_delta":
			if d.Usage.OutputTokens > 0 {
				outTok = d.Usage.OutputTokens
			}
		case "error":
			if d.Error != nil {
				streamErr = fmt.Errorf("gateway: anthropic stream error (%s): %s", d.Error.Type, d.Error.Message)
			}
		}
		return nil
	})
	if streamErr != nil {
		return 0, 0, streamErr
	}
	if perr != nil {
		return 0, 0, fmt.Errorf("gateway: read anthropic stream: %w", perr)
	}

	if inTok == 0 {
		inTok = estimateMessagesTokens(msgs)
	}
	if outTok == 0 {
		outTok = estimateTokens(out.String())
	}
	return inTok, outTok, nil
}

// splitSystem separates leading/any system messages (concatenated into the
// top-level system string Anthropic expects) from the user/assistant turns.
func splitSystem(msgs []contracts.Message) (system string, conv []anthropicMessage) {
	var sys []string
	conv = make([]anthropicMessage, 0, len(msgs))
	for _, m := range msgs {
		role := normalizeRole(m.Role)
		if role == "system" {
			if strings.TrimSpace(m.Content) != "" {
				sys = append(sys, m.Content)
			}
			continue
		}
		conv = append(conv, anthropicMessage{Role: role, Content: m.Content})
	}
	return strings.Join(sys, "\n\n"), conv
}
