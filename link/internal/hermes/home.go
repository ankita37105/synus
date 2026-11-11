package hermes

import (
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/synus/link/internal/envfile"
)

// DefaultPort is the agent API port on Synus VPSes (the installer writes it to .env).
const DefaultPort = "8650"

// FromHome builds a client for the agent whose settings live in $SYNUS_HOME/.env:
// API_SERVER_HOST (default 127.0.0.1), API_SERVER_PORT (default 8650) and
// API_SERVER_KEY, which is re-read on every request. SYNUS_AGENT_URL overrides the address.
//
// keyFile, when non-empty, is read for the API key instead of .env. On installed nodes
// synus-link runs as its own user and cannot read the agent home at all, so the
// installer copies the key to the link state dir.
func FromHome(home, keyFile string) *Client {
	envPath := filepath.Join(home, ".env")
	base := strings.TrimSpace(os.Getenv("SYNUS_AGENT_URL"))
	if base == "" {
		vars, _ := envfile.Parse(envPath)
		host, port := vars["API_SERVER_HOST"], vars["API_SERVER_PORT"]
		// The agent API only ever listens on loopback; never send the key elsewhere.
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			host = "127.0.0.1"
		}
		if port == "" {
			port = DefaultPort
		}
		base = "http://" + net.JoinHostPort(host, port)
	}
	return &Client{
		BaseURL: base,
		Key: func() string {
			if keyFile != "" {
				b, err := os.ReadFile(keyFile)
				if err == nil {
					return strings.TrimSpace(string(b))
				}
			}
			vars, _ := envfile.Parse(envPath)
			return vars["API_SERVER_KEY"]
		},
	}
}
