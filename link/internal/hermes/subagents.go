package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Subagents of a run (docs/agent-panel-contract.md section 6): the run-scoped routes
// GET/POST /v1/runs/{id}/subagents, .../{sid}/steer|pause|resume|stop and
// .../pause-all|resume-all|stop-all. Errors come back as *APIError (404 unknown subagent,
// 409 with code agent_finished | agent_running | limit | not_running, 501/405 when the agent
// has no such route).

// SubagentInfo is one row of GET /v1/runs/{id}/subagents.
type SubagentInfo struct {
	SubagentID     string  `json:"subagent_id"`
	ParentID       string  `json:"parent_id,omitempty"`
	Depth          int     `json:"depth,omitempty"`
	Goal           string  `json:"goal,omitempty"`
	Model          string  `json:"model,omitempty"`
	Role           string  `json:"role,omitempty"`
	Name           string  `json:"name,omitempty"`
	Status         string  `json:"status,omitempty"`
	StartedAt      float64 `json:"started_at,omitempty"` // unix seconds (or ms; callers normalise)
	ToolCount      int     `json:"tool_count,omitempty"`
	LastTool       string  `json:"last_tool,omitempty"`
	AcceptingSteer *bool   `json:"accepting_steer,omitempty"`
	Paused         bool    `json:"paused,omitempty"`
	UserSpawned    bool    `json:"user_spawned,omitempty"`
	RetryOf        string  `json:"retry_of,omitempty"`
}

// SubagentList is the GET reply.
type SubagentList struct {
	Subagents []SubagentInfo `json:"subagents"`
	AllPaused bool           `json:"all_paused"`
}

// SpawnSubagentRequest is the body of POST /v1/runs/{id}/subagents (spawn or retry).
type SpawnSubagentRequest struct {
	Goal    string `json:"goal,omitempty"`
	Name    string `json:"name,omitempty"`
	Role    string `json:"role,omitempty"`
	Model   string `json:"model,omitempty"`
	Context string `json:"context,omitempty"`
	RetryOf string `json:"retry_of,omitempty"`
}

// SpawnSubagentReply is the 202 reply of a spawn.
type SpawnSubagentReply struct {
	SubagentID string `json:"subagent_id"`
	Goal       string `json:"goal"`
	Model      string `json:"model"`
	Role       string `json:"role"`
	Name       string `json:"name"`
}

func subagentsPath(runID string) string {
	return "/v1/runs/" + url.PathEscape(runID) + "/subagents"
}

// ListSubagents is GET /v1/runs/{id}/subagents.
func (c *Client) ListSubagents(ctx context.Context, runID string) (SubagentList, error) {
	var out SubagentList
	err := c.doSub(ctx, http.MethodGet, subagentsPath(runID), nil, &out)
	return out, err
}

// SpawnSubagent is POST /v1/runs/{id}/subagents.
func (c *Client) SpawnSubagent(ctx context.Context, runID string, req SpawnSubagentRequest) (SpawnSubagentReply, error) {
	var out SpawnSubagentReply
	if err := c.doSub(ctx, http.MethodPost, subagentsPath(runID), req, &out); err != nil {
		return out, err
	}
	if out.SubagentID == "" {
		return out, errors.New("agent api returned no subagent_id")
	}
	return out, nil
}

// SteerSubagent is POST /v1/runs/{id}/subagents/{sid}/steer; it returns "queued" or "rejected".
func (c *Client) SteerSubagent(ctx context.Context, runID, subagentID, text string) (string, error) {
	var out struct {
		Status string `json:"status"`
	}
	err := c.doSub(ctx, http.MethodPost, subagentsPath(runID)+"/"+url.PathEscape(subagentID)+"/steer",
		map[string]any{"input": text}, &out)
	if err != nil {
		return "", err
	}
	if out.Status == "" {
		out.Status = "queued"
	}
	return out.Status, nil
}

// SubagentControl is POST /v1/runs/{id}/subagents/{sid}/{verb}; verb is pause, resume or stop.
func (c *Client) SubagentControl(ctx context.Context, runID, subagentID, verb string) error {
	switch verb {
	case "pause", "resume", "stop":
	default:
		return errors.New("unknown subagent control")
	}
	return c.doSub(ctx, http.MethodPost, subagentsPath(runID)+"/"+url.PathEscape(subagentID)+"/"+verb, map[string]any{}, nil)
}

// SubagentsAll is POST /v1/runs/{id}/subagents/{verb}; verb is pause-all, resume-all or stop-all.
func (c *Client) SubagentsAll(ctx context.Context, runID, verb string) error {
	switch verb {
	case "pause-all", "resume-all", "stop-all":
	default:
		return errors.New("unknown subagent control")
	}
	return c.doSub(ctx, http.MethodPost, subagentsPath(runID)+"/"+verb, map[string]any{}, nil)
}

// ProbeSubagents reports whether the agent serves the subagent routes. It asks for the
// subagents of a run that cannot exist: an agent with the routes answers 2xx or a JSON error
// with a code (run_not_found / not_running); one without answers a bare 404, 405 or 501.
func (c *Client) ProbeSubagents(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err := c.ListSubagents(ctx, "synus-probe-0")
	if err == nil {
		return true
	}
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.Status == http.StatusMethodNotAllowed || ae.Status == http.StatusNotImplemented || ae.Status >= 500 {
		return false
	}
	return ae.Code != ""
}

// doSub is doJSON that also reads a top-level {"code","message"|"error"} error body, which the
// subagent routes may use instead of the OpenAI envelope.
func (c *Client) doSub(ctx context.Context, method, path string, body any, out any) error {
	req, err := c.newReq(ctx, method, path, body)
	if err != nil {
		return err
	}
	resp, err := c.hc().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		e := parseAPIError(resp.StatusCode, data)
		var ae *APIError
		if errors.As(e, &ae) && ae.Code == "" {
			var flat struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Error   any    `json:"error"`
			}
			if json.Unmarshal(data, &flat) == nil && flat.Code != "" {
				ae.Code = flat.Code
				if s, ok := flat.Error.(string); ok && flat.Message == "" {
					flat.Message = s
				}
				ae.Message = flat.Message
			}
		}
		return e
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}
