package hermes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
)

// MaxRawBody caps a proxied admin reply (matches the agent_api reply limit).
const MaxRawBody = 512 << 10

// ErrRawTooLarge means the agent's reply exceeded MaxRawBody.
var ErrRawTooLarge = errors.New("agent reply is too large")

// Raw sends one request to the agent's API server and returns the status and body
// as they are, for the allowlisted agent_api proxy. A non-2xx status is not an error
// here: the panel shows what the agent said. The caller has already checked the
// method and path against its allowlist; the path must start with "/".
func (c *Client) Raw(ctx context.Context, method, path, query string, body []byte) (int, []byte, error) {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") {
		return 0, nil, errors.New("invalid path")
	}
	url := strings.TrimRight(c.BaseURL, "/") + path
	if query != "" {
		url += "?" + query
	}
	var rd io.Reader
	if len(body) > 0 {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return 0, nil, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.Key != nil {
		if k := c.Key(); k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
	}
	resp, err := c.hc().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxRawBody+1))
	if err != nil {
		return 0, nil, err
	}
	if len(data) > MaxRawBody {
		return resp.StatusCode, nil, ErrRawTooLarge
	}
	return resp.StatusCode, data, nil
}
