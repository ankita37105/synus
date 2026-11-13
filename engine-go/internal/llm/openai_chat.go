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
		if m.Role == "assistant" && strings.TrimSpace(m.Content) == "" && len(m.ToolCalls) == 0 {
			continue // an empty assistant turn is rejected by some backends
		}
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
	if req.ReasoningEffort != "" && acceptsReasoningEffort(c.provider, req.Model) {
		if c.provider == "openrouter" {
			body["reasoning"] = map[string]any{"effort": req.ReasoningEffort}
		} else {
			body["reasoning_effort"] = req.ReasoningEffort
		}
	}
	return json.Marshal(body)
}

// oaDelta is the delta (or final message) of one chat completion choice. Every
// field is decoded leniently: vendors send arrays, objects, floats and strings
// interchangeably.
type oaDelta struct {
	Content          json.RawMessage `json:"content"`
	ReasoningContent json.RawMessage `json:"reasoning_content"`
	Reasoning        json.RawMessage `json:"reasoning"`
	ReasoningDetails []struct {
		Text    string `json:"text"`
		Summary string `json:"summary"`
	} `json:"reasoning_details"`
	Refusal   json.RawMessage `json:"refusal"`
	ToolCalls []struct {
		Index    json.RawMessage `json:"index"`
		ID       string          `json:"id"`
		Function struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

func (d oaDelta) thinking() string {
	if s := lenientString(d.ReasoningContent); s != "" {
		return s
	}
	if s := lenientString(d.Reasoning); s != "" {
		return s
	}
	var sb strings.Builder
	for _, r := range d.ReasoningDetails {
		sb.WriteString(r.Text)
		if r.Text == "" {
			sb.WriteString(r.Summary)
		}
	}
	return sb.String()
}

// rawArgs turns tool-call arguments (a string, or a JSON object some vendors
// send unquoted) into the argument text.
func rawArgs(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var out string
		if json.Unmarshal(raw, &out) == nil {
			return out
		}
	}
	return s
}

type oaChoice struct {
	Delta        oaDelta         `json:"delta"`
	Message      oaDelta         `json:"message"`
	FinishReason json.RawMessage `json:"finish_reason"`
}

type oaUsage struct {
	PromptTokens     json.RawMessage `json:"prompt_tokens"`
	CompletionTokens json.RawMessage `json:"completion_tokens"`
}

type oaChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []oaChoice      `json:"choices"`
	Usage   *oaUsage        `json:"usage"`
}

const maxReasoningBytes = 512 << 10

func (c *openAIChat) Stream(ctx context.Context, req Request, onDelta func(Delta) error) (Message, Usage, error) {
	msg, u, err := c.stream(ctx, req, onDelta)
	if err != nil && req.ReasoningEffort != "" && UnsupportedParam(err) {
		req.ReasoningEffort = ""
		return c.stream(ctx, req, onDelta)
	}
	return msg, u, err
}

func (c *openAIChat) stream(ctx context.Context, req Request, onDelta func(Delta) error) (Message, Usage, error) {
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
		thinking strings.Builder
		refusal  strings.Builder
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
	// apply folds one delta (or final message) into the reply.
	apply := func(d oaDelta, isMessage bool) error {
		if s := d.thinking(); s != "" && thinking.Len() < maxReasoningBytes && !(isMessage && thinking.Len() > 0) {
			thinking.WriteString(s)
			if err := onDelta(Delta{Thinking: s}); err != nil {
				return &cbError{err}
			}
		}
		if s := lenientString(d.Refusal); s != "" && refusal.Len() < 64<<10 {
			refusal.WriteString(s)
		}
		if s := lenientString(d.Content); s != "" {
			if err := room.take(len(s)); err != nil {
				return err
			}
			text.WriteString(s)
			if err := onDelta(Delta{Text: s}); err != nil {
				return &cbError{err}
			}
		}
		for _, tc := range d.ToolCalls {
			var idx int
			rawIdx := strings.TrimSpace(string(tc.Index))
			hasIdx := rawIdx != "" && rawIdx != "null"
			switch {
			case hasIdx:
				idx = lenientInt(tc.Index)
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
			args := rawArgs(tc.Function.Arguments)
			if err := room.take(len(args)); err != nil {
				return err
			}
			if tc.ID != "" {
				p.id = tc.ID
			}
			if tc.Function.Name != "" {
				p.name = tc.Function.Name
			}
			p.args.WriteString(args)
		}
		return nil
	}
	err = readSSE(resp.Body, func(ev sseEvent) error {
		if done || ev.Data == "" {
			return nil
		}
		if strings.TrimSpace(ev.Data) == "[DONE]" {
			done = true
			return nil
		}
		var chunk oaChunk
		if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
			// Never drop a chunk because one field has an odd shape: decode
			// the parts independently.
			chunk = lenientChunk([]byte(ev.Data))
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
			usage = Usage{InputTokens: lenientInt(chunk.Usage.PromptTokens), OutputTokens: lenientInt(chunk.Usage.CompletionTokens)}
		}
		for _, ch := range chunk.Choices {
			var fr string
			if len(ch.FinishReason) > 0 && string(ch.FinishReason) != "null" {
				_ = json.Unmarshal(ch.FinishReason, &fr)
			}
			if fr != "" {
				finished = true
				reason = fr
			}
			if err := apply(ch.Delta, false); err != nil {
				return err
			}
			// A final chunk shaped like a non-streaming response is only
			// used when nothing was streamed before it.
			if text.Len() == 0 && len(calls) == 0 {
				if err := apply(ch.Message, true); err != nil {
					return err
				}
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
	msg := Message{Role: "assistant", Content: text.String(), ToolCalls: finishCalls(calls), StopReason: oaStopReason(reason),
		Reasoning: thinking.String(), Refusal: refusal.String()}
	if verr := c.validateReply(msg, reason); verr != nil {
		return Message{}, usage, verr
	}
	u := usage
	if err := onDelta(Delta{ToolCalls: msg.ToolCalls, Done: true, Usage: &u}); err != nil {
		return Message{}, usage, err
	}
	return msg, usage, nil
}

// lenientChunk decodes a chunk field by field, so a malformed field does not
// discard the rest of the chunk.
func lenientChunk(data []byte) oaChunk {
	var out oaChunk
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil {
		return out
	}
	out.Error = top["error"]
	if raw, ok := top["usage"]; ok {
		var u oaUsage
		if json.Unmarshal(raw, &u) == nil {
			out.Usage = &u
		}
	}
	var rawChoices []json.RawMessage
	if json.Unmarshal(top["choices"], &rawChoices) == nil {
		for _, rc := range rawChoices {
			var parts map[string]json.RawMessage
			if json.Unmarshal(rc, &parts) != nil {
				continue
			}
			var ch oaChoice
			ch.FinishReason = parts["finish_reason"]
			_ = json.Unmarshal(parts["delta"], &ch.Delta)
			_ = json.Unmarshal(parts["message"], &ch.Message)
			out.Choices = append(out.Choices, ch)
		}
	}
	return out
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
