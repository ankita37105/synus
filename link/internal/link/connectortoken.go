package link

import (
	"strings"

	"github.com/synus/link/internal/vault"
)

// connectorRunToken is the run's scoped hub token, handed to the agent so it can send it as
// X-Synus-Run-Token on connector (MCP) calls and the hub attributes each call to this exact task.
// The MCP server entry is one shared connection with static headers, so the token travels with the
// run (POST /v1/runs connector_run_token) instead of living in config. "" from hubs that issue no
// scoped token (they keep guessing the node's newest running task). Never log the result.
func connectorRunToken(d RunData) string {
	if !strings.HasPrefix(d.LLMToken, vault.HubLLMTokenPrefix) || strings.ContainsAny(d.LLMToken, " \r\n\t") {
		return ""
	}
	return d.LLMToken
}
