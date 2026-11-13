package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// cbError marks an error returned by the caller's onDelta so it is passed
// back unchanged.
type cbError struct{ err error }

func (c *cbError) Error() string { return c.err.Error() }
func (c *cbError) Unwrap() error { return c.err }

func unwrapCB(err error) (error, bool) {
	var c *cbError
	if errors.As(err, &c) {
		return c.err, true
	}
	return err, false
}

type openAIChat struct{ *base_ }

func (c *openAIChat) ListModels(ctx context.Context) ([]string, error) {
	return c.listModels(ctx, "/models")
}

type oaMessage struct {
	Role       string       `json:"role"`
	Content    any          `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	Name       string       `json:"name,omitempty"`
}

type oaToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func (c *openAIChat) buildBody(req Request) ([]byte, error) {
	msgs := make([]oaMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := oaMessage{Role: m.Role, Content: m.Content}
		if m.Role == "user" && len(m.Parts) > 0 {
			om.Content = oaParts(m.Parts)
		}
		switch m.Role {
		case "assistant":
			for _, tc := range m.ToolCalls {
				o := oaToolCall{ID: tc.ID, Type: "function"}
				o.Function.Name = tc.Name
				o.Function.Arguments = string(rawOrEmpty(tc.Arguments))
				om.ToolCalls = append(om.ToolCalls, o)
			}
			if m.Content == "" && len(m.ToolCalls) > 0 {
				om.Content = nil
			}
		case "tool":
			om.ToolCallID = m.ToolCallID
			if m.Name != "" {
				om.Name = m.Name
			}
		}
		msgs = append(msgs, om)
	}
	body := map[string]any{
		"model":          req.Model,
		"messages":       msgs,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": toolSchema(t)}})
		}
		body["tools"] = tools
	}
	if req.MaxTokens > 0 {
		if c.provider == "openai" {
			body["max_completion_tokens"] = req.MaxTokens
		} else {
			body["max_tokens"] = req.MaxTokens
		}
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	return json.Marshal(body)
}

func (c *openAIChat) Stream(ctx context.Context, req Request, onDelta func(Delta) error) (Message, Usage, error) {
	body, err := c.buildBody(req)
	if err != nil {
		return Message{}, Usage{}, c.errorf(0, "%s: could not encode request: %v", c.provider, err)
	}
	ctx, cancel := context.WithTimeout(ctx, streamLimit)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, "/chat/completions", body, true)
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()

	var (
		text     strings.Builder
		calls    = map[int]*pendingCall{}
		usage    Usage
		room     budget
		done     bool // [DONE] seen
		finished bool // a choice reported finish_reason
		reason   string
		// Tool-call deltas without "index": slots are assigned by call id.
		byID    = map[string]int{}
		lastIdx = -1
		nextIdx = 0
	)
	err = readSSE(resp.Body, func(ev sseEvent) error {
		if done || ev.Data == "" {
			return nil
		}
		if strings.TrimSpace(ev.Data) == "[DONE]" {
			done = true
			return nil
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    *int   `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
			return nil // tolerate keep-alive / vendor noise
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			var kind struct {
				Type string `json:"type"`
				Code any    `json:"code"`
			}
			_ = json.Unmarshal(chunk.Error, &kind)
			return c.eventErr(kind.Type+" "+fmt.Sprint(kind.Code), extractErrMessage([]byte(`{"error":`+string(chunk.Error)+`}`)))
		}
		if chunk.Usage != nil {
			usage = Usage{InputTokens: chunk.Usage.PromptTokens, OutputTokens: chunk.Usage.CompletionTokens}
		}
		for _, ch := range chunk.Choices {
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				finished = true
				reason = *ch.FinishReason
			}
			if ch.Delta.Content != "" {
				if err := room.take(len(ch.Delta.Content)); err != nil {
					return err
				}
				text.WriteString(ch.Delta.Content)
				if err := onDelta(Delta{Text: ch.Delta.Content}); err != nil {
					return &cbError{err}
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				var idx int
				switch {
				case tc.Index != nil:
					idx = *tc.Index
				case tc.ID != "":
					// No index: a new id starts a new call, a known id continues it.
					if j, ok := byID[tc.ID]; ok {
						idx = j
					} else {
						idx = nextIdx
					}
				case lastIdx >= 0:
					idx = lastIdx // id-less continuation of the current call
				default:
					idx = nextIdx
				}
				if tc.ID != "" {
					if _, ok := byID[tc.ID]; !ok {
						byID[tc.ID] = idx
					}
				}
				if idx >= nextIdx {
					nextIdx = idx + 1
				}
				lastIdx = idx
				p, err := getCall(calls, idx)
				if err != nil {
					return err
				}
				if err := room.take(len(tc.Function.Arguments)); err != nil {
					return err
				}
				if tc.ID != "" {
					p.id = tc.ID
				}
				if tc.Function.Name != "" {
					p.name = tc.Function.Name
				}
				p.args.WriteString(tc.Function.Arguments)
			}
		}
		return nil
	})
	if err != nil {
		if e, ok := unwrapCB(err); ok {
			return Message{}, usage, e
		}
		return Message{}, usage, c.streamErr(ctx, err)
	}
	if !done && !finished {
		return Message{}, usage, c.streamErr(ctx, errStreamEarly)
	}
	msg := Message{Role: "assistant", Content: text.String(), ToolCalls: finishCalls(calls), StopReason: oaStopReason(reason)}
	u := usage
	if err := onDelta(Delta{ToolCalls: msg.ToolCalls, Done: true, Usage: &u}); err != nil {
		return Message{}, usage, err
	}
	return msg, usage, nil
}

// dataURL encodes an image part as a data: URL.
func dataURL(p Part) string {
	return "data:" + p.MIME + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
}

func oaParts(parts []Part) []map[string]any {
	out := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "image":
			out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL(p)}})
		default:
			out = append(out, map[string]any{"type": "text", "text": p.Text})
		}
	}
	return out
}

// oaStopReason normalises an OpenAI-style finish_reason.
func oaStopReason(r string) string {
	switch r {
	case "length", "max_tokens":
		return StopLength
	case "tool_calls", "function_call":
		return StopToolCalls
	case "stop", "end_turn":
		return StopEnd
	}
	return r
}
