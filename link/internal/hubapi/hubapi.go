// Package hubapi holds the plain-HTTP calls synus-link makes to the hub.
package hubapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/synus/link/internal/httpx"
)

// MaxBundleBytes caps an agent bundle download.
const MaxBundleBytes = 1 << 30

// MaxLinkBytes caps a synus-link binary download.
const MaxLinkBytes = 256 << 20

// RegisterRequest is the body of POST /api/node/register.
type RegisterRequest struct {
	JoinToken         string `json:"join_token"`
	PubKey            string `json:"pubkey"`
	PubKeyFingerprint string `json:"pubkey_fingerprint"`
	AgentVersion      string `json:"agent_version"`
	Hostname          string `json:"hostname"`
}

// RegisterResponse is the hub's answer.
type RegisterResponse struct {
	NodeID    string `json:"node_id"`
	NodeToken string `json:"node_token"`
}

// Register exchanges a join token for a node token.
func Register(ctx context.Context, hc *http.Client, hubURL string, req RegisterRequest) (*RegisterResponse, error) {
	body, _ := json.Marshal(req)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(hubURL, "/")+"/api/node/register", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	if hc == nil {
		hc = httpx.Client(30*time.Second, false)
	}
	resp, err := hc.Do(r)
	if err != nil {
		return nil, fmt.Errorf("register request failed: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("hub rejected registration (%d): %s", resp.StatusCode, ErrorMessage(data))
	}
	var out RegisterResponse
	if err := json.Unmarshal(data, &out); err != nil || out.NodeID == "" || out.NodeToken == "" {
		return nil, fmt.Errorf("hub returned an invalid registration response")
	}
	return &out, nil
}

// ErrorMessage extracts {"error":{"message"}} from a hub error body.
func ErrorMessage(data []byte) string {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error.Message != "" {
		return clip(e.Error.Message)
	}
	return clip(strings.TrimSpace(string(data)))
}

func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Artifact is a downloaded file plus the hub's X-Synus-* headers (trust = https + sha256).
type Artifact struct {
	Path    string
	SHA256  string // X-Synus-SHA256 (lowercase hex; "" when absent)
	Version string // X-Synus-Version
}

// ErrTooLarge is returned when a download exceeds its cap.
var ErrTooLarge = errors.New("download exceeds the size limit")

// DownloadRetryDelays spaces the retries of a download that hit a transient failure (network
// error, 5xx, 429): right after a hub redeploy the proxy answers 503 for a few seconds, and a
// link that reconnects at once must not report that as a failed update (it paused rollouts).
var DownloadRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second}

// errTransient marks a download failure worth retrying.
type errTransient struct{ err error }

func (e errTransient) Error() string { return e.err.Error() }
func (e errTransient) Unwrap() error { return e.err }

// Download GETs rawURL into destPath (0600), sending the node token when non-empty,
// refusing more than maxBytes, and returns the X-Synus-* headers. Transient failures are
// retried (DownloadRetryDelays) until ctx ends.
func Download(ctx context.Context, hc *http.Client, rawURL, nodeToken, destPath string, maxBytes int64) (*Artifact, error) {
	for i := 0; ; i++ {
		a, err := downloadOnce(ctx, hc, rawURL, nodeToken, destPath, maxBytes)
		var te errTransient
		if err == nil || !errors.As(err, &te) || i >= len(DownloadRetryDelays) {
			if errors.As(err, &te) {
				err = te.err
			}
			return a, err
		}
		select {
		case <-ctx.Done():
			return nil, te.err
		case <-time.After(DownloadRetryDelays[i]):
		}
	}
}

func downloadOnce(ctx context.Context, hc *http.Client, rawURL, nodeToken, destPath string, maxBytes int64) (*Artifact, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if nodeToken != "" {
		req.Header.Set("Authorization", "Bearer "+nodeToken)
	}
	if hc == nil {
		hc = httpx.Client(0, false)
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("download: %w", err)
		}
		return nil, errTransient{fmt.Errorf("download: %w", err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		err := fmt.Errorf("download: hub returned %d: %s", resp.StatusCode, ErrorMessage(b))
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return nil, errTransient{err}
		}
		return nil, err
	}
	if resp.ContentLength > maxBytes {
		return nil, ErrTooLarge
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxBytes {
		err = ErrTooLarge
	}
	if err != nil {
		_ = os.Remove(destPath)
		return nil, fmt.Errorf("download: %w", err)
	}
	a := &Artifact{Path: destPath, SHA256: strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Synus-SHA256"))), Version: strings.TrimSpace(resp.Header.Get("X-Synus-Version"))}
	return a, nil
}

// BundleURL is /api/node/bundle?version=.
func BundleURL(hubURL, version string) string {
	return strings.TrimRight(hubURL, "/") + "/api/node/bundle?version=" + url.QueryEscape(version)
}

// LinkBinaryURL is /api/node/link-binary?os=&arch=.
func LinkBinaryURL(hubURL, goos, goarch string) string {
	return strings.TrimRight(hubURL, "/") + "/api/node/link-binary?os=" + url.QueryEscape(goos) + "&arch=" + url.QueryEscape(goarch)
}
