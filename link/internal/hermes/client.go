// Package hermes is the client for the local agent's OpenAI-compatible API server
// (Hermes Agent gateway/platforms/api_server*.py): /v1/runs and friends.
package hermes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Message is one chat message sent as conversation history.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// RunRequest is the body of POST /v1/runs.
type RunRequest struct {
	Input               string    `json:"input"`
	ConversationHistory []Message `json:"conversation_history,omitempty"`
	Instructions        string    `json:"instructions,omitempty"`
	// Provider is a provider name from config.yaml (providers: map); Model the model id.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// Event is one SSE frame of GET /v1/runs/{id}/events. Fields holds the JSON payload
// ("event", "run_id", "timestamp", "seq" plus event-specific keys).
type Event struct {
	Seq    int
	Name   string
	Fields map[string]any
}

// Str returns a string field or "".
func (e Event) Str(k string) string {
	if s, ok := e.Fields[k].(string); ok {
		return s
	}
	return ""
}

// Num returns a numeric field or 0.
func (e Event) Num(k string) float64 {
	if f, ok := e.Fields[k].(float64); ok {
		return f
	}
	return 0
}

// Bool returns a boolean field or false.
func (e Event) Bool(k string) bool {
	b, _ := e.Fields[k].(bool)
	return b
}

// APIError is a non-2xx answer from the agent API.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("agent api %d %s: %s", e.Status, e.Code, e.Message)
}

// Client talks to the agent API. Key is called per request so a rotated
// API_SERVER_KEY in .env is picked up without a restart.
type Client struct {
	BaseURL string
	Key     func() string
	HTTP    *http.Client
}

func (c *Client) hc() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Client) newReq(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Key != nil {
		if k := c.Key(); k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
	}
	return req, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	req, err := c.newReq(ctx, method, path, body)
	if err != nil {
		return err
	}
	resp, err := c.hc().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		return parseAPIError(resp.StatusCode, data)
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// parseAPIError understands the OpenAI error envelope {"error":{"message","code"}}.
func parseAPIError(status int, data []byte) error {
	var e struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	ae := &APIError{Status: status}
	if json.Unmarshal(data, &e) == nil && e.Error.Message != "" {
		ae.Code, ae.Message = e.Error.Code, e.Error.Message
	} else {
		ae.Message = strings.TrimSpace(string(data))
		if len(ae.Message) > 200 {
			ae.Message = ae.Message[:200]
		}
	}
	return ae
}

// StartRun admits a run (202 {run_id,status}) and returns its id.
func (c *Client) StartRun(ctx context.Context, rr RunRequest) (string, error) {
	var out struct {
		RunID string `json:"run_id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/runs", rr, &out); err != nil {
		return "", err
	}
	if out.RunID == "" {
		return "", errors.New("agent api returned no run_id")
	}
	return out.RunID, nil
}

// Status is GET /v1/runs/{id}; the map carries "status" (queued, running,
// waiting_for_approval, stopping, completed, failed, cancelled, interrupted), "output", "error".
func (c *Client) Status(ctx context.Context, runID string) (map[string]any, error) {
	var out map[string]any
	err := c.doJSON(ctx, http.MethodGet, "/v1/runs/"+url.PathEscape(runID), nil, &out)
	return out, err
}

// Stop is POST /v1/runs/{id}/stop.
func (c *Client) Stop(ctx context.Context, runID string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(runID)+"/stop", map[string]any{}, nil)
}

// Approve is POST /v1/runs/{id}/approval. choice is once|session|always|deny.
func (c *Client) Approve(ctx context.Context, runID, choice, requestID string) error {
	body := map[string]any{"choice": choice}
	if requestID != "" {
		body["request_id"] = requestID
	}
	return c.doJSON(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(runID)+"/approval", body, nil)
}

// Health is GET /health (unauthenticated on the agent side).
func (c *Client) Health(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodGet, "/health", nil, nil)
}

// Terminal reports whether a run status string is final.
func Terminal(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "interrupted":
		return true
	}
	return false
}

// Stream reads GET /v1/runs/{id}/events from after lastSeq (-1 for all), calling fn
// for each event until the stream closes, ctx ends, or fn returns false.
// Comment frames (": open", ": keepalive", ": stream closed") are skipped.
func (c *Client) Stream(ctx context.Context, runID string, lastSeq int, fn func(Event) bool) error {
	req, err := c.newReq(ctx, http.MethodGet, "/v1/runs/"+url.PathEscape(runID)+"/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if lastSeq >= 0 {
		req.Header.Set("Last-Event-ID", strconv.Itoa(lastSeq))
	}
	// Streams are long-lived: no overall client timeout, ctx governs.
	hc := &http.Client{Transport: c.hc().Transport}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return parseAPIError(resp.StatusCode, data)
	}
	return ParseSSE(resp.Body, fn)
}

// ParseSSE decodes an SSE stream of JSON "data:" frames.
func ParseSSE(r io.Reader, fn func(Event) bool) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var dataBuf strings.Builder
	seq := -1
	flush := func() bool {
		defer func() { dataBuf.Reset(); seq = -1 }()
		if dataBuf.Len() == 0 {
			return true
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(dataBuf.String()), &fields); err != nil {
			return true // ignore malformed frame
		}
		ev := Event{Seq: seq, Fields: fields}
		ev.Name = ev.Str("event")
		if seq < 0 {
			ev.Seq = int(ev.Num("seq"))
		}
		return fn(ev)
	}
	for {
		line, err := br.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if !flush() {
				return nil
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "id:"):
			if n, convErr := strconv.Atoi(strings.TrimSpace(line[3:])); convErr == nil {
				seq = n
			}
		case strings.HasPrefix(line, "data:"):
			if dataBuf.Len() > 0 {
				dataBuf.WriteByte('\n')
			}
			dataBuf.WriteString(strings.TrimPrefix(line[5:], " "))
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				flush()
				return nil
			}
			return err
		}
	}
}

// PID returns the agent process id from GET /health/detailed (Bearer auth). It is
// used to confirm that a restart actually replaced the process.
func (c *Client) PID(ctx context.Context) (int, error) {
	var out struct {
		PID int `json:"pid"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/health/detailed", nil, &out); err != nil {
		return 0, err
	}
	if out.PID <= 0 {
		return 0, errors.New("agent did not report a pid")
	}
	return out.PID, nil
}

// Job is the subset of an agent cron job (GET /api/jobs) that synus-link reports.
type Job struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Schedule        map[string]any `json:"schedule"`
	ScheduleDisplay string         `json:"schedule_display"`
	Enabled         *bool          `json:"enabled"`
	State           string         `json:"state"`
	NextRunAt       any            `json:"next_run_at"`
	LastStatus      *string        `json:"last_status"`
}

// ListJobs is GET /api/jobs?include_disabled=true.
func (c *Client) ListJobs(ctx context.Context) ([]Job, error) {
	var out struct {
		Jobs []Job `json:"jobs"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/jobs?include_disabled=true", nil, &out); err != nil {
		return nil, err
	}
	return out.Jobs, nil
}

// SetJobEnabled is POST /api/jobs/{id}/resume (enabled) or /pause.
func (c *Client) SetJobEnabled(ctx context.Context, jobID string, enabled bool) error {
	verb := "pause"
	if enabled {
		verb = "resume"
	}
	return c.doJSON(ctx, http.MethodPost, "/api/jobs/"+url.PathEscape(jobID)+"/"+verb, map[string]any{}, nil)
}
