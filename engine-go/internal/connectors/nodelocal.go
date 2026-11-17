package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// TypeNodeMCP is a catalog "node_local" connector: a stdio MCP server that runs
// on one of the user's servers. The row's Account is the node id and MCPHeader
// the server name in the agent's mcp_servers config; the env the user entered
// lives in the encrypted blob like every other connector secret.
const TypeNodeMCP = "node_mcp"

// ErrNodeLocalDuplicate is returned when the entry is already connected to that server.
var ErrNodeLocalDuplicate = errors.New("connectors: this connector is already connected to that server")

// NodeSpec is what the agent on a server needs to run a node_local entry.
type NodeSpec struct {
	Name    string            `json:"-"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env,omitempty"`
}

var (
	nodeNameBadRE = regexp.MustCompile(`[^a-z0-9_.-]+`)
	nodeEnvRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
)

// NodeServerName is the mcp_servers key for a catalog entry. The "synus-"
// prefix is what the agent requires before it will touch an entry.
func NodeServerName(catalogID string) string {
	n := nodeNameBadRE.ReplaceAllString(strings.ToLower(catalogID), "-")
	n = strings.Trim(n, "-.")
	if len(n) > 80 {
		n = n[:80]
	}
	return "synus-" + n
}

// entryEnvNames lists the env variable names of an entry (the catalog uses a
// list of names; an object keyed by name is accepted too).
func entryEnvNames(raw json.RawMessage) []string {
	var names []string
	if json.Unmarshal(raw, &names) == nil {
		return names
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		for k := range obj {
			names = append(names, k)
		}
	}
	return names
}

// entryCommand turns the catalog command (a string, or an argv array) into a
// program and arguments. A string with shell operators runs under sh -c.
func entryCommand(raw json.RawMessage) (string, []string, error) {
	var argv []string
	if json.Unmarshal(raw, &argv) != nil {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", nil, fmt.Errorf("%w: catalog entry has no command", ErrInvalidArgs)
		}
		s = strings.TrimSpace(s)
		if strings.Contains(s, "&&") || strings.ContainsAny(s, "|;<>$`") {
			return "sh", []string{"-c", s}, nil
		}
		argv = strings.Fields(s)
	}
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return "", nil, fmt.Errorf("%w: catalog entry has no command", ErrInvalidArgs)
	}
	return argv[0], argv[1:], nil
}

// NodeLocalSpec validates the user's env values against the entry and returns
// what to push to the server. Values for names the entry does not list are refused.
func (m *Manager) NodeLocalSpec(entryID string, env map[string]string) (CatalogEntry, NodeSpec, error) {
	e, err := m.CatalogEntry(entryID)
	if err != nil {
		return CatalogEntry{}, NodeSpec{}, err
	}
	if e.Kind != KindNodeLocal {
		return CatalogEntry{}, NodeSpec{}, fmt.Errorf("%w: not a node-local connector", ErrInvalidArgs)
	}
	cmd, args, err := entryCommand(e.Command)
	if err != nil {
		return CatalogEntry{}, NodeSpec{}, err
	}
	allowed := map[string]bool{}
	for _, n := range entryEnvNames(e.Env) {
		allowed[n] = true
	}
	clean := map[string]string{}
	for k, v := range env {
		if !allowed[k] || !nodeEnvRE.MatchString(k) {
			return CatalogEntry{}, NodeSpec{}, fmt.Errorf("%w: unknown setting %q", ErrInvalidArgs, k)
		}
		if strings.ContainsAny(v, "\r\n\x00") || len(v) > 8192 {
			return CatalogEntry{}, NodeSpec{}, fmt.Errorf("%w: invalid value for %s", ErrInvalidArgs, k)
		}
		if strings.TrimSpace(v) != "" {
			clean[k] = v
		}
	}
	return e, NodeSpec{Name: NodeServerName(e.ID), Command: cmd, Args: args, Env: clean}, nil
}

// SaveNodeLocal stores the connection (env sealed in the blob). One entry can be
// connected once per server.
func (m *Manager) SaveNodeLocal(ctx context.Context, userID string, e CatalogEntry, nodeID, label string, spec NodeSpec) (Connector, error) {
	label, err := cleanLabel(label, e.Name)
	if err != nil {
		return Connector{}, err
	}
	existing, err := m.st.ListConnectors(ctx, userID)
	if err != nil {
		return Connector{}, err
	}
	for _, x := range existing {
		if x.Type == TypeNodeMCP && x.Account == nodeID && x.CatalogID == e.ID {
			return Connector{}, ErrNodeLocalDuplicate
		}
	}
	rec := Record{Connector: Connector{
		ID: newID(), UserID: userID, Type: TypeNodeMCP, Label: label, Status: StatusConnected,
		Account: nodeID, Scopes: []string{}, MCPHeader: spec.Name, CatalogID: e.ID, CreatedAt: m.now().UTC(),
	}}
	if err := m.save(ctx, rec, secretBlob{Env: spec.Env}); err != nil {
		return Connector{}, err
	}
	return rec.Connector, nil
}

// NodeLocalTarget returns the node and mcp_servers name of a node_local
// connector, or ErrNotFound / ErrWrongType.
func (m *Manager) NodeLocalTarget(ctx context.Context, userID, id string) (nodeID, name string, err error) {
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return "", "", err
	}
	if rec.Type != TypeNodeMCP {
		return "", "", ErrWrongType
	}
	return rec.Account, rec.MCPHeader, nil
}
