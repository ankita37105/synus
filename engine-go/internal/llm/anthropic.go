package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
)

type anthropicMessages struct{ *base_ }

func (c *anthropicMessages) ListModels(ctx context.Context) ([]string, error) {
	return c.listModels(ctx, "/models?limit=1000")
}

type anBlock map[string]any

type anMessage struct {
	Role    string    `json:"role"`
	Content []anBlock `json:"content"`
}

func (c *anthropicMessages) buildBody(req Request) ([]byte, error) {
	var system []string
	var msgs []anMessage
	push := func(role string, b anBlock) {
		// Anthropic requires alternating roles: merge consecutive same-role turns.
		if n := len(msgs); n > 0 && msgs[n-1].Role == role {
			msgs[n-1].Content = append(msgs[n-1].Content, b)
			return
		}
		msgs = append(msgs, anMessage{Role: role, Content: []anBlock{b}})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			system = append(system, m.Content)
		case "assistant":
			if m.Content != "" {
				push("assistant", anBlock{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				push("assistant", anBlock{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": rawOrEmpty(tc.Arguments)})
			}
		case "tool":
			push("user", anBlock{"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Content})
		default:
			if len(m.Parts) > 0 {
				for _, p := range m.Parts {
					switch {
					case p.Type == "image":
						push("user", anBlock{"type": "image", "source": map[string]any{"type": "base64", "media_type": p.MIME, "data": base64.StdEncoding.EncodeToString(p.Data)}})
					case p.Text != "":
						push("user", anBlock{"type": "text", "text": p.Text})
					}
				}
			} else if m.Content != "" {
				push("user", anBlock{"type": "text", "text": m.Content})
			}
		}
	}
	max := req.MaxTokens
	if max <= 0 {
		max = 4096
	}
	body := map[string]any{"model": req.Model, "max_tokens": max, "messages": msgs, "stream": true}
	if len(system) > 0 {
		body["system"] = strings.Join(system, "\n\n")
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": toolSchema(t)})
		}
		body["tools"] = tools
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	return json.Marshal(body)
}

func (c *anthropicMessages) Stream(ctx context.Context, req Request, onDelta func(Delta) error) (Message, Usage, error) {
	body, err := c.buildBody(req)
	if err != nil {
		return Message{}, Usage{}, c.errorf(0, "%s: could not encode request: %v", c.provider, err)
	}
	ctx, cancel := context.WithTimeout(ctx, streamLimit)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, "/messages", body, true)
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()

	var (
		thinking strings.Builder
		rawStop  string
		text     strings.Builder
		calls    = map[int]*pendingCall{}
		usage    Usage
		room     budget
		done     bool // message_stop (or a stop_reason) seen
		reason   string
	)
	err = readSSE(resp.Body, func(ev sseEvent) error {
		if done || ev.Data == "" {
			return nil
		}
		var e struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				Usage struct {
					InputTokens              int `json:"input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					OutputTokens             int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
			ContentBlock struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
				Thinking    string `json:"thinking"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(ev.Data), &e); err != nil {
			return nil
		}
		typ := e.Type
		if typ == "" {
			typ = ev.Event
		}
		switch typ {
		case "message_start":
			u := e.Message.Usage
			usage.InputTokens = u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
			usage.OutputTokens = u.OutputTokens
		case "content_block_start":
			if e.ContentBlock.Type == "tool_use" {
				p, err := getCall(calls, e.Index)
				if err != nil {
					return err
				}
				p.id, p.name = e.ContentBlock.ID, e.ContentBlock.Name
				p.args.Reset()
			}
		case "content_block_delta":
			switch e.Delta.Type {
			case "text_delta":
				if e.Delta.Text != "" {
					if err := room.take(len(e.Delta.Text)); err != nil {
						return err
					}
					text.WriteString(e.Delta.Text)
					if err := onDelta(Delta{Text: e.Delta.Text}); err != nil {
						return &cbError{err}
					}
				}
			case "thinking_delta":
				if e.Delta.Thinking != "" && thinking.Len() < maxReasoningBytes {
					thinking.WriteString(e.Delta.Thinking)
					if err := onDelta(Delta{Thinking: e.Delta.Thinking}); err != nil {
						return &cbError{err}
					}
				}
			case "input_json_delta":
				if p := calls[e.Index]; p != nil {
					if err := room.take(len(e.Delta.PartialJSON)); err != nil {
						return err
					}
					p.args.WriteString(e.Delta.PartialJSON)
				}
			}
		case "message_delta":
			if e.Usage.OutputTokens > 0 {
				usage.OutputTokens = e.Usage.OutputTokens
			}
			if e.Delta.StopReason != "" {
				// All content blocks are complete once a stop_reason arrives.
				done = true
				rawStop = e.Delta.StopReason
				reason = anStopReason(e.Delta.StopReason)
			}
		case "message_stop":
			done = true
		case "error":
			msg := e.Error.Message
			if msg == "" {
				msg = e.Error.Type
			}
			return c.eventErr(e.Error.Type, msg)
		}
		return nil
	})
	if err != nil {
		if e, ok := unwrapCB(err); ok {
			return Message{}, usage, e
		}
		return Message{}, usage, c.streamErr(ctx, err)
	}
	if !done {
		return Message{}, usage, c.streamErr(ctx, errStreamEarly)
	}
	msg := Message{Role: "assistant", Content: text.String(), ToolCalls: finishCalls(calls), StopReason: reason, Reasoning: thinking.String()}
	if verr := c.validateReply(msg, rawStop); verr != nil {
		return Message{}, usage, verr
	}
	u := usage
	if err := onDelta(Delta{ToolCalls: msg.ToolCalls, Done: true, Usage: &u}); err != nil {
		return Message{}, usage, err
	}
	return msg, usage, nil
}

// anStopReason normalises an Anthropic stop_reason.
func anStopReason(r string) string {
	switch r {
	case "max_tokens":
		return StopLength
	case "tool_use":
		return StopToolCalls
	case "end_turn", "stop_sequence":
		return StopEnd
	case "pause_turn":
		return StopPause
	}
	return r
}
