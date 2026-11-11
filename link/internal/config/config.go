// Package config resolves paths and persists the node's registration state.
//
// Two directories matter:
//
//   - SYNUS_HOME (agent home, default ~/.synus; installer: /home/synus/.synus), owned by
//     the agent user. On installed nodes synus-link never touches it directly; it is
//     changed only through spool jobs run as the agent user.
//   - SYNUS_LINK_STATE (link state, default $SYNUS_HOME/link for development; installer:
//     /var/lib/synus-link, 0700, user synus-link). Holds the X25519 private key, the
//     node token, replay state and the installed release seq. The agent unit cannot
//     see it (InaccessiblePaths=).
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/httpx"
)

// Version of the synus-link binary (set with -ldflags -X ...config.Version=).
var Version = "0.2.0"

// Home returns $SYNUS_HOME, defaulting to ~/.synus.
func Home() (string, error) {
	if h := strings.TrimSpace(os.Getenv("SYNUS_HOME")); h != "" {
		return h, nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home dir: %w", err)
	}
	return filepath.Join(u, ".synus"), nil
}

// FromEnv builds Paths from SYNUS_HOME, SYNUS_LINK_STATE and SYNUS_SPOOL.
func FromEnv() (Paths, error) {
	home, err := Home()
	if err != nil {
		return Paths{}, err
	}
	return Paths{
		Home:  home,
		State: strings.TrimSpace(os.Getenv("SYNUS_LINK_STATE")),
		Spool: strings.TrimSpace(os.Getenv("SYNUS_SPOOL")),
	}, nil
}

// Paths groups the files synus-link owns.
type Paths struct {
	Home  string // agent home
	State string // link state dir ("" = Home/link)
	Spool string // spool dir ("" = direct mode: link writes the agent home itself)
}

// LinkDir is the link state directory.
func (p Paths) LinkDir() string {
	if p.State != "" {
		return p.State
	}
	return filepath.Join(p.Home, "link")
}

// KeyFile is the X25519 private key.
func (p Paths) KeyFile() string { return filepath.Join(p.LinkDir(), "key") }

// StateFile is the registration state.
func (p Paths) StateFile() string { return filepath.Join(p.LinkDir(), "state.json") }

// ReplayFile holds the last accepted envelope ts per secret id.
func (p Paths) ReplayFile() string { return filepath.Join(p.LinkDir(), "replay.json") }

// ReleaseFile holds the installed agent version and release seq.
func (p Paths) ReleaseFile() string { return filepath.Join(p.LinkDir(), "release.json") }

// AgentKeyFile holds a copy of the agent API_SERVER_KEY (written by the installer).
func (p Paths) AgentKeyFile() string { return filepath.Join(p.LinkDir(), "agent-api-key") }

// RulesFile caches the last pushed rules (used for the per-run rules note).
func (p Paths) RulesFile() string { return filepath.Join(p.LinkDir(), "rules.json") }

// CtlDir holds the trigger files watched by the installer's systemd path units.
func (p Paths) CtlDir() string { return filepath.Join(p.LinkDir(), "ctl") }

// TmpDir is link's private download directory.
func (p Paths) TmpDir() string { return filepath.Join(p.LinkDir(), "tmp") }

// State is what register persists.
type State struct {
	HubURL      string `json:"hub_url"`
	NodeID      string `json:"node_id"`
	NodeToken   string `json:"node_token"`
	InsecureDev bool   `json:"insecure_dev,omitempty"`
}

// ErrNotRegistered means no state.json exists yet.
var ErrNotRegistered = errors.New("node is not registered; run `synus-link register` first")

// LoadState reads state.json.
func (p Paths) LoadState() (*State, error) {
	b, err := os.ReadFile(p.StateFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotRegistered
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("corrupt state.json: %w", err)
	}
	if s.NodeToken == "" || s.HubURL == "" {
		return nil, errors.New("state.json is incomplete")
	}
	return &s, nil
}

// SaveState writes state.json with mode 0600.
func (p Paths) SaveState(s *State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p.StateFile(), b, 0o600)
}

// Release is the installed agent release (release.json).
type Release struct {
	AgentVersion string `json:"agent_version"`
	AgentSeq     uint64 `json:"agent_seq"`
}

// LoadRelease reads release.json (zero value when absent).
func (p Paths) LoadRelease() (Release, error) {
	var r Release
	b, err := os.ReadFile(p.ReleaseFile())
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("corrupt release.json: %w", err)
	}
	return r, nil
}

// SaveRelease writes release.json (0600).
func (p Paths) SaveRelease(r Release) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p.ReleaseFile(), b, 0o600)
}

// ReleaseStore adapts Paths to update.SeqStore.
type ReleaseStore struct{ P Paths }

// AgentRelease returns the installed version and seq.
func (s ReleaseStore) AgentRelease() (string, uint64, error) {
	r, err := s.P.LoadRelease()
	return r.AgentVersion, r.AgentSeq, err
}

// SetAgentRelease records a successful install.
func (s ReleaseStore) SetAgentRelease(v string, seq uint64) error {
	return s.P.SaveRelease(Release{AgentVersion: v, AgentSeq: seq})
}

// ValidateHubURL enforces https; http is only accepted with insecureDev and a loopback host.
func ValidateHubURL(raw string, insecureDev bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid hub url %q", raw)
	}
	if u.User != nil {
		return nil, errors.New("hub url must not contain credentials")
	}
	switch u.Scheme {
	case "https":
		return u, nil
	case "http":
		if !insecureDev {
			return nil, errors.New("hub url must be https (use --insecure-dev for localhost testing only)")
		}
		if httpx.IsLoopback(u.Hostname()) {
			return u, nil
		}
		return nil, errors.New("--insecure-dev only allows loopback hosts")
	}
	return nil, fmt.Errorf("unsupported hub url scheme %q", u.Scheme)
}

// WSURL converts the hub url to the websocket link endpoint.
func WSURL(hub *url.URL) string {
	c := *hub
	if c.Scheme == "https" {
		c.Scheme = "wss"
	} else {
		c.Scheme = "ws"
	}
	c.Path = strings.TrimRight(c.Path, "/") + "/api/node/link"
	return c.String()
}

// InstalledSocket is the delegation socket of installed nodes (systemd RuntimeDirectory=synus-link).
const InstalledSocket = "/run/synus-link/link.sock"

// SockFile is the local delegation socket (docs: "Local delegation"). SYNUS_LINK_SOCK wins;
// installed nodes (SYNUS_SPOOL set) use /run/synus-link/link.sock because link cannot write
// the agent home; development uses $SYNUS_HOME/run/link.sock as in the contract.
func (p Paths) SockFile() string {
	if s := strings.TrimSpace(os.Getenv("SYNUS_LINK_SOCK")); s != "" {
		return s
	}
	if p.Spool != "" {
		return InstalledSocket
	}
	return filepath.Join(p.Home, "run", "link.sock")
}
