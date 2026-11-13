package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

type openAIResponses struct{ *base_ }

func (c *openAIResponses) ListModels(ctx context.Context) ([]string, error) {
	return c.listModels(ctx, "/models")
}

func (c *openAIResponses) buildBody(req Request) ([]byte, error) {
	var instr []string
	input := []map[string]any{}
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			instr = append(instr, m.Content)
		case "assistant":
			if m.Content != "" {
				input = append(input, map[string]any{"role": "assistant", "content": m.Content})
			}
			for _, tc := range m.ToolCalls {
				input = append(input, map[string]any{"type": "function_call", "call_id": tc.ID,
					"name": tc.Name, "arguments": string(rawOrEmpty(tc.Arguments))})
			}
		case "tool":
			input = append(input, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": m.Content})
		default:
			var content any = m.Content
			if len(m.Parts) > 0 {
				content = rParts(m.Parts)
			}
			input = append(input, map[string]any{"role": "user", "content": content})
		}
	}
	body := map[string]any{"model": req.Model, "input": input, "stream": true, "store": false}
	if len(instr) > 0 {
		body["instructions"] = strings.Join(instr, "\n\n")
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{"type": "function", "name": t.Name,
				"description": t.Description, "parameters": toolSchema(t)})
		}
		body["tools"] = tools
	}
	if req.MaxTokens > 0 {
		body["max_output_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.ReasoningEffort != "" && acceptsReasoningEffort(c.provider, req.Model) {
		body["reasoning"] = map[string]any{"effort": req.ReasoningEffort}
	}
	return json.Marshal(body)
}

func (c *openAIResponses) Stream(ctx context.Context, req Request, onDelta func(Delta) error) (Message, Usage, error) {
	msg, u, err := c.stream(ctx, req, onDelta)
	if err != nil && req.ReasoningEffort != "" && UnsupportedParam(err) {
		req.ReasoningEffort = ""
		return c.stream(ctx, req, onDelta)
	}
	return msg, u, err
}

func (c *openAIResponses) stream(ctx context.Context, req Request, onDelta func(Delta) error) (Message, Usage, error) {
	body, err := c.buildBody(req)
	if err != nil {
		return Message{}, Usage{}, c.errorf(0, "%s: could not encode request: %v", c.provider, err)
	}
	ctx, cancel := context.WithTimeout(ctx, streamLimit)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, "/responses", body, true)
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()

	var (
		thinking strings.Builder
		refusal  strings.Builder
		text     strings.Builder
		calls    = map[int]*pendingCall{}
		byItem   = map[string]int{}
		final    = map[int]bool{}
		usage    Usage
		room     budget
		done     bool // response.completed / response.incomplete seen
		reason   string
	)
	err = readSSE(resp.Body, func(ev sseEvent) error {
		if done || ev.Data == "" {
			return nil
		}
		var e struct {
			Type        string `json:"type"`
			Delta       string `json:"delta"`
			ItemID      string `json:"item_id"`
			OutputIndex int    `json:"output_index"`
			Message     string `json:"message"`
			Item        struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"item"`
			Response struct {
				Usage *struct {
					InputTokens  json.RawMessage `json:"input_tokens"`
					OutputTokens json.RawMessage `json:"output_tokens"`
				} `json:"usage"`
				Error *struct {
					Message string `json:"message"`
					Code    string `json:"code"`
				} `json:"error"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
			} `json:"response"`
			Code  string `json:"code"`
			Error *struct {
				Message string `json:"message"`
				Code    string `json:"code"`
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
		case "response.output_text.delta":
			if e.Delta != "" {
				if err := room.take(len(e.Delta)); err != nil {
					return err
				}
				text.WriteString(e.Delta)
				if err := onDelta(Delta{Text: e.Delta}); err != nil {
					return &cbError{err}
				}
			}
		case "response.refusal.delta":
			if refusal.Len() < 64<<10 {
				refusal.WriteString(e.Delta)
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if e.Delta != "" && thinking.Len() < maxReasoningBytes {
				thinking.WriteString(e.Delta)
				if err := onDelta(Delta{Thinking: e.Delta}); err != nil {
					return &cbError{err}
				}
			}
		case "response.output_item.added":
			if e.Item.Type == "function_call" {
				p, err := getCall(calls, e.OutputIndex)
				if err != nil {
					return err
				}
				p.id, p.name = e.Item.CallID, e.Item.Name
				if p.id == "" {
					p.id = e.Item.ID
				}
				p.args.Reset()
				byItem[e.Item.ID] = e.OutputIndex
			}
		case "response.function_call_arguments.delta":
			idx, ok := byItem[e.ItemID]
			if !ok {
				idx = e.OutputIndex
			}
			if p := calls[idx]; p != nil && !final[idx] {
				if err := room.take(len(e.Delta)); err != nil {
					return err
				}
				p.args.WriteString(e.Delta)
			}
		case "response.output_item.done":
			if e.Item.Type == "function_call" {
				idx := e.OutputIndex
				p, err := getCall(calls, idx)
				if err != nil {
					return err
				}
				if e.Item.CallID != "" {
					p.id = e.Item.CallID
				}
				if e.Item.Name != "" {
					p.name = e.Item.Name
				}
				if e.Item.Arguments != "" {
					if err := room.take(len(e.Item.Arguments)); err != nil {
						return err
					}
					p.args.Reset()
					p.args.WriteString(e.Item.Arguments)
				}
				final[idx] = true
			}
		case "response.completed", "response.incomplete":
			if u := e.Response.Usage; u != nil {
				usage = Usage{InputTokens: lenientInt(u.InputTokens), OutputTokens: lenientInt(u.OutputTokens)}
			}
			done = true
			reason = StopEnd
			if typ == "response.incomplete" {
				reason = "incomplete"
				if d := e.Response.IncompleteDetails; d != nil && d.Reason != "" {
					reason = d.Reason
				}
				if reason == "max_output_tokens" {
					reason = StopLength
				}
			}
		case "response.failed":
			msg, code := "the response failed", ""
			if e.Response.Error != nil && e.Response.Error.Message != "" {
				msg, code = e.Response.Error.Message, e.Response.Error.Code
			}
			return c.eventErr(code, msg)
		case "error":
			msg, code := e.Message, e.Code
			if e.Error != nil && e.Error.Message != "" {
				msg, code = e.Error.Message, e.Error.Code
			}
			return c.eventErr(code, msg)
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
	msg := Message{Role: "assistant", Content: text.String(), ToolCalls: finishCalls(calls), StopReason: reason,
		Reasoning: thinking.String(), Refusal: refusal.String()}
	if verr := c.validateReply(msg, reason); verr != nil {
		return Message{}, usage, verr
	}
	if reason == StopEnd && len(msg.ToolCalls) > 0 {
		msg.StopReason = StopToolCalls
	}
	u := usage
	if err := onDelta(Delta{ToolCalls: msg.ToolCalls, Done: true, Usage: &u}); err != nil {
		return Message{}, usage, err
	}
	return msg, usage, nil
}

func rParts(parts []Part) []map[string]any {
	out := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		switch p.Type {
		case "image":
			out = append(out, map[string]any{"type": "input_image", "image_url": dataURL(p)})
		default:
			out = append(out, map[string]any{"type": "input_text", "text": p.Text})
		}
	}
	return out
}
