package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Error is a provider failure with a readable, key-free message.
type Error struct {
	Status  int // HTTP status, 0 for transport/stream errors
	Message string
	// Retryable marks a transient transport or stream failure (connection
	// dropped, stream cut short, provider overloaded mid-stream). HTTP 429 and
	// 5xx are retryable regardless; see IsRetryable.
	Retryable bool
	// Kind classifies an unusable but transport-complete reply (see ErrKind).
	Kind ErrKind
}

func (e *Error) Error() string { return e.Message }

var (
	retryBase    = 500 * time.Millisecond // tests shrink this
	maxAttempts  = 4
	streamLimit  = 15 * time.Minute
	listLimit    = 30 * time.Second
	maxErrorBody = 2048

	// Stream limits: a provider (or a tenant's custom base_url) must not be
	// able to exhaust hub memory. Variables so tests can shrink them.
	maxSSELine     = 1 << 20 // one SSE line
	maxSSEEvent    = 2 << 20 // data of one event
	maxStreamBytes = 8 << 20 // reply text plus all tool-call arguments
	maxToolCalls   = 128     // distinct tool calls in one reply
)

var (
	// errStreamTooLarge is returned when a stream exceeds the limits above.
	errStreamTooLarge = errors.New("the model response is too large")
	// errStreamEarly is returned when a stream ends without its terminal event.
	errStreamEarly = errors.New("stream ended early (the connection closed before the model finished)")
)

// base_ holds what every adapter shares.
type base_ struct {
	provider, style, baseURL, key string
	extra                         map[string]string
	hc                            *http.Client
}

var keyLike = regexp.MustCompile(`(sk-[A-Za-z0-9_\-]{8,}|AIza[A-Za-z0-9_\-]{20,}|(?i:bearer)\s+[A-Za-z0-9._\-]{8,}|gsk_[A-Za-z0-9]{8,}|xai-[A-Za-z0-9]{8,})`)

// ScrubKeys replaces key-shaped strings (sk-..., AIza..., bearer ..., gsk_..., xai-...)
// in s with "[redacted]". Use it on provider text that is relayed to a caller.
func ScrubKeys(s string) string { return keyLike.ReplaceAllString(s, "[redacted]") }

// redact removes the API key (and key-shaped strings) from s.
func (b *base_) redact(s string) string {
	if len(b.key) >= 4 {
		s = strings.ReplaceAll(s, b.key, "[redacted]")
	}
	for _, v := range b.extra {
		if len(v) >= 8 {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	return keyLike.ReplaceAllString(s, "[redacted]")
}

func (b *base_) errorf(status int, format string, a ...any) *Error {
	return &Error{Status: status, Message: b.redact(fmt.Sprintf(format, a...))}
}

func (b *base_) transportErr(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return b.retryable(b.errorf(0, "%s: request timed out", b.provider))
	}
	// url.Error includes the URL; keep only the cause.
	if u := errors.Unwrap(err); u != nil {
		err = u
	}
	return b.retryable(b.errorf(0, "%s: could not reach the model API: %v", b.provider, err))
}

func (b *base_) setHeaders(r *http.Request) {
	r.Header.Set("User-Agent", "synus-hub")
	switch b.style {
	case StyleAnthropic:
		if b.key != "" {
			r.Header.Set("x-api-key", b.key)
		}
		r.Header.Set("anthropic-version", "2023-06-01")
	default:
		if b.key != "" {
			r.Header.Set("Authorization", "Bearer "+b.key)
		}
	}
	for k, v := range b.extra {
		r.Header.Set(k, v)
	}
}

type retryAfterErr struct {
	err   error
	after time.Duration
}

func (r *retryAfterErr) Error() string { return r.err.Error() }

// do sends one request, retrying 429/5xx and transport errors with backoff.
// On success the caller owns resp.Body.
func (b *base_) do(ctx context.Context, method, path string, body []byte, stream bool) (*http.Response, error) {
	return b.doN(ctx, method, path, body, stream, maxAttempts)
}

// doN is do with an explicit attempt budget (1 = no retries).
func (b *base_) doN(ctx context.Context, method, path string, body []byte, stream bool, attempts int) (*http.Response, error) {
	if attempts < 1 {
		attempts = 1
	}
	var last error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			wait := retryBase << (attempt - 1)
			if ra, ok := last.(*retryAfterErr); ok {
				if ra.after > 0 {
					wait = ra.after
				}
				last = ra.err
			}
			if wait > 15*time.Second {
				wait = 15 * time.Second
			}
			select {
			case <-ctx.Done():
				return nil, b.transportErr(ctx.Err())
			case <-time.After(wait):
			}
		}
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, b.baseURL+path, rd)
		if err != nil {
			return nil, b.errorf(0, "%s: bad request: %v", b.provider, err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		b.setHeaders(req)
		resp, err := b.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, b.transportErr(ctx.Err())
			}
			last = b.transportErr(err)
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}
		e := b.httpError(resp)
		resp.Body.Close()
		if resp.StatusCode == 429 && IsQuotaError(e.Status, e.Message) {
			return nil, e // a used-up plan quota does not come back within seconds
		}
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			last = &retryAfterErr{err: e, after: parseRetryAfter(resp.Header.Get("Retry-After"))}
			continue
		}
		return nil, e
	}
	if ra, ok := last.(*retryAfterErr); ok {
		return nil, ra.err
	}
	return nil, last
}

func parseRetryAfter(v string) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	return 0
}

// httpError builds a readable message from an error response.
func (b *base_) httpError(resp *http.Response) *Error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, int64(maxErrorBody)))
	msg := extractErrMessage(raw)
	hint := ""
	switch resp.StatusCode {
	case 401, 403:
		hint = " (check the API key and its permissions)"
	case 404:
		hint = " (check the model name and base URL)"
	case 429:
		hint = " (rate limited or out of quota)"
	default:
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			hint = " (redirects are not followed; set the final API URL as base_url)"
		}
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return b.errorf(resp.StatusCode, "%s returned %d%s: %s", b.provider, resp.StatusCode, hint, truncate(msg, 400))
}

func extractErrMessage(raw []byte) string {
	var v struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  string          `json:"detail"`
	}
	if json.Unmarshal(raw, &v) == nil {
		if len(v.Error) > 0 {
			var s string
			if json.Unmarshal(v.Error, &s) == nil && s != "" {
				return s
			}
			var o struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(v.Error, &o) == nil && o.Message != "" {
				return o.Message
			}
		}
		if v.Message != "" {
			return v.Message
		}
		if v.Detail != "" {
			return v.Detail
		}
	}
	return strings.TrimSpace(string(raw))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// sseEvent is one server-sent event.
type sseEvent struct{ Event, Data string }

// readSSE calls fn for every event until EOF or an fn error. A line longer
// than maxSSELine or an event with more than maxSSEEvent bytes of data fails
// with errStreamTooLarge before it is buffered.
func readSSE(r io.Reader, fn func(sseEvent) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var ev string
	var data strings.Builder
	have := false
	flush := func() error {
		if !have {
			return nil
		}
		e := sseEvent{Event: ev, Data: strings.TrimSuffix(data.String(), "\n")}
		ev, have = "", false
		data.Reset()
		return fn(e)
	}
	var long []byte // a line that did not fit in the reader's buffer
	for {
		chunk, err := br.ReadSlice('\n')
		if len(long)+len(chunk) > maxSSELine {
			return errStreamTooLarge
		}
		if err == bufio.ErrBufferFull {
			long = append(long, chunk...)
			continue
		}
		var line string
		if long != nil {
			line = string(append(long, chunk...))
			long = nil
		} else {
			line = string(chunk)
		}
		if len(line) > 0 {
			line = strings.TrimRight(line, "\r\n")
			switch {
			case line == "":
				if e := flush(); e != nil {
					return e
				}
			case strings.HasPrefix(line, ":"):
			case strings.HasPrefix(line, "event:"):
				ev = strings.TrimSpace(line[6:])
				have = true
			case strings.HasPrefix(line, "data:"):
				d := strings.TrimPrefix(line[5:], " ")
				if data.Len()+len(d)+1 > maxSSEEvent {
					return errStreamTooLarge
				}
				data.WriteString(d)
				data.WriteByte('\n')
				have = true
			}
		}
		if err != nil {
			if err == io.EOF {
				return flush()
			}
			return err
		}
	}
}

// pendingCall accumulates a streamed tool call.
type pendingCall struct {
	id, name string
	args     strings.Builder
}

// budget caps the bytes one stream may accumulate (text plus tool arguments).
type budget struct{ used int }

func (b *budget) take(n int) error {
	b.used += n
	if b.used > maxStreamBytes {
		return errStreamTooLarge
	}
	return nil
}

// getCall returns the pending call at idx, creating it unless that would
// exceed maxToolCalls.
func getCall(m map[int]*pendingCall, idx int) (*pendingCall, error) {
	if p := m[idx]; p != nil {
		return p, nil
	}
	if len(m) >= maxToolCalls {
		return nil, errStreamTooLarge
	}
	p := &pendingCall{}
	m[idx] = p
	return p, nil
}

// finishCalls assembles the streamed calls in index order. Arguments that
// are not a JSON object (truncated or malformed) become {} with ArgsError
// set, so the conversation stays encodable for the next request.
func finishCalls(m map[int]*pendingCall) []ToolCall {
	idx := make([]int, 0, len(m))
	for i := range m {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	var out []ToolCall
	for _, i := range idx {
		p := m[i]
		if p.name == "" {
			continue
		}
		args := strings.TrimSpace(p.args.String())
		if args == "" {
			args = "{}"
		}
		id := p.id
		if id == "" {
			id = "call_" + strconv.Itoa(i)
		}
		tc := ToolCall{ID: id, Name: p.name, Arguments: json.RawMessage(args)}
		if !jsonObject([]byte(args)) {
			tc.Arguments = json.RawMessage("{}")
			tc.ArgsError = "the model sent tool arguments that are not a valid JSON object"
		}
		out = append(out, tc)
	}
	return out
}

// jsonObject reports whether b is one valid JSON object.
func jsonObject(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && b[0] == '{' && json.Valid(b)
}

// rawOrEmpty returns r, or {} when r is empty or not a JSON object, so one
// bad stored tool call cannot make every later request unencodable.
func rawOrEmpty(r json.RawMessage) json.RawMessage {
	if !jsonObject(r) {
		return json.RawMessage("{}")
	}
	return r
}

func toolSchema(t Tool) json.RawMessage {
	if len(bytes.TrimSpace(t.Parameters)) == 0 {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return t.Parameters
}

// parseModelList reads {"data":[{"id":..}]} (or {"models":[{"name"|"id":..}]}).
func parseModelList(r io.Reader) ([]string, error) {
	var v struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&v); err != nil {
		return nil, fmt.Errorf("could not read model list: %w", err)
	}
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		id = strings.TrimPrefix(id, "models/")
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, d := range v.Data {
		add(d.ID)
	}
	for _, m := range v.Models {
		if m.ID != "" {
			add(m.ID)
		} else {
			add(m.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (b *base_) listModels(ctx context.Context, path string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, listLimit)
	defer cancel()
	// One attempt: the list is advisory, and retrying a failing provider on
	// every page load only adds load and latency.
	resp, err := b.doN(ctx, http.MethodGet, path, nil, false, 1)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := parseModelList(resp.Body)
	if err != nil {
		return nil, b.errorf(0, "%s: %v", b.provider, err)
	}
	return out, nil
}

func (b *base_) streamErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return err
	}
	if ctx.Err() != nil {
		return b.transportErr(ctx.Err())
	}
	if errors.Is(err, errStreamTooLarge) {
		return b.errorf(0, "%s: %v", b.provider, err)
	}
	if errors.Is(err, errStreamEarly) {
		return b.retryable(b.errorf(0, "%s: %v", b.provider, err))
	}
	// A read error mid-stream: connection reset, unexpected EOF, and so on.
	return b.retryable(b.errorf(0, "%s: stream failed: %v", b.provider, err))
}

func (b *base_) retryable(e *Error) *Error {
	e.Retryable = true
	return e
}

// eventErr builds the error for an error event inside a stream. Such events
// are transient (overloaded, upstream interrupted) unless they look like a
// problem with the request itself. kind is the provider's error type, if any.
func (b *base_) eventErr(kind, msg string) *Error {
	e := b.errorf(0, "%s: %s", b.provider, truncate(msg, 400))
	if !permanentMessage(kind + " " + msg) {
		e.Retryable = true
	}
	return e
}

// permanentHints mark a failure that retrying the same request cannot fix.
var permanentHints = []string{
	"invalid_request", "invalid request", "authentication", "permission", "unauthorized", "forbidden",
	"api key", "api_key", "context length", "context_length", "maximum context", "too many tokens",
	"prompt is too long", "content policy", "content_policy", "content_filter", "safety",
	"not_found_error", "model not found", "billing", "insufficient_quota",
}

// transientHints mark a failure worth retrying.
var transientHints = []string{
	"overloaded", "interrupted", "connection reset", "connection refused", "broken pipe", "unexpected eof",
	"stream ended early", "stream failed", "could not reach the model api", "temporarily unavailable",
	"server_error", "internal server error", "api_error", "timed out", "try again",
}

func permanentMessage(s string) bool {
	l := strings.ToLower(s)
	for _, h := range permanentHints {
		if strings.Contains(l, h) {
			return true
		}
	}
	return false
}

// IsRetryable reports whether err is a transient model failure worth
// retrying the same request for: a dropped connection or stream, a stream cut
// short, a provider overload, HTTP 408, 429 or 5xx. Cancellation, deadlines
// of the caller's context, bad keys, bad requests and other 4xx are not.
func IsRetryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var e *Error
	if errors.As(err, &e) {
		switch e.Kind {
		case KindEmpty, KindFiltered, KindTruncatedReasoning:
			return true
		case KindRefused:
			return false
		}
		switch {
		case e.Status == 429 || e.Status == 408 || e.Status >= 500:
			return true
		case e.Status != 0:
			return false
		case e.Retryable:
			return true
		}
	}
	if errors.Is(err, errStreamEarly) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if permanentMessage(err.Error()) {
		return false
	}
	l := strings.ToLower(err.Error())
	for _, h := range transientHints {
		if strings.Contains(l, h) {
			return true
		}
	}
	return false
}

// outputCaps are known output-token ceilings for model families whose limit
// is below what the hub asks for. First match wins (lowercased model name).
var outputCaps = []struct {
	match string
	cap   int
}{
	{"claude-3-5", 8192}, {"claude-3.5", 8192},
	{"claude-3-haiku", 4096}, {"claude-3-opus", 4096}, {"claude-3-sonnet", 4096},
	{"gpt-4o", 16384}, {"gpt-4-turbo", 4096}, {"gpt-4-0", 4096}, {"gpt-4-1106", 4096}, {"gpt-3.5", 4096},
	{"deepseek-chat", 8192}, {"deepseek-v3", 8192}, {"deepseek-coder", 8192},
	{"llama3-", 8192}, {"llama-3.1-8b-instant", 8192}, {"mixtral-8x7b", 8192}, {"gemma2", 8192},
}

// ClampMaxTokens lowers want to the model's known output limit, if any.
func ClampMaxTokens(model string, want int) int {
	if IsReasoningModel(model) && want < reasoningFloor {
		want = reasoningFloor
	}
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if m == "gpt-4" {
		return min(want, 4096)
	}
	for _, c := range outputCaps {
		if strings.Contains(m, c.match) {
			return min(want, c.cap)
		}
	}
	return want
}
