package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/synus/link/internal/httpx"
	"github.com/synus/link/internal/hubapi"
	"github.com/synus/link/internal/vault"
)

// fetchHubLLMToken asks the hub (POST /api/node/llm-token, authenticated by the
// node token) for this node's LLM-only credential. That credential, not the node
// token, goes into the agent-readable config.yaml: it only works under the hub's
// /api/node/llm/* proxy and dies when the node token rotates.
func fetchHubLLMToken(ctx context.Context, hc *http.Client, hubURL, nodeToken string) (string, error) {
	if hc == nil {
		hc = httpx.Client(30*time.Second, false)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(hubURL, "/")+"/api/node/llm-token", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+nodeToken)
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("hub unreachable: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("hub refused the model token request (%d): %s", resp.StatusCode, hubapi.ErrorMessage(body))
	}
	var out struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(body, &out) != nil || !strings.HasPrefix(out.Token, vault.HubLLMTokenPrefix) {
		return "", errors.New("hub returned an invalid model token")
	}
	return out.Token, nil
}
