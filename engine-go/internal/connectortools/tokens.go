package connectortools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
)

// NodeTokenPrefix marks per-node connector tokens.
const NodeTokenPrefix = "synmcp_"

// NodeIdentity is who a connector token belongs to.
type NodeIdentity struct{ UserID, NodeID string }

// Tokens issues and verifies the per-node bearer tokens servers use to reach
// the hub's MCP endpoint. Only sha256 hashes are kept, one live token per
// node: issuing a new one revokes the previous one (rotation on every link
// (re)connect). State is in memory: after a hub restart nodes reconnect, which
// issues fresh tokens (see IssueNodeToken's caller contract).
type Tokens struct {
	mu     sync.Mutex
	byHash map[string]NodeIdentity
	byNode map[string]string // nodeID -> hash
}

// NewTokens returns an empty registry.
func NewTokens() *Tokens {
	return &Tokens{byHash: map[string]NodeIdentity{}, byNode: map[string]string{}}
}

func hashTok(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// IssueNodeToken mints a new token for (userID, nodeID), revoking any earlier
// one. The link hub calls it on every node (re)connect and hands the result to
// synus-link in push_config.mcp.token. Safe on a nil receiver (returns an error).
func (t *Tokens) IssueNodeToken(_ context.Context, userID, nodeID string) (string, error) {
	if t == nil {
		return "", errors.New("connector tokens are not enabled")
	}
	if userID == "" || nodeID == "" {
		return "", errors.New("user and node are required")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := NodeTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	h := hashTok(tok)
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.byNode[nodeID]; ok {
		delete(t.byHash, old)
	}
	t.byHash[h] = NodeIdentity{UserID: userID, NodeID: nodeID}
	t.byNode[nodeID] = h
	return tok, nil
}

// Lookup resolves a token to its node; ok is false for unknown/revoked tokens.
func (t *Tokens) Lookup(tok string) (NodeIdentity, bool) {
	if t == nil || !strings.HasPrefix(tok, NodeTokenPrefix) || len(tok) > 128 {
		return NodeIdentity{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	id, ok := t.byHash[hashTok(tok)]
	return id, ok
}

// Revoke drops a node's token (node deleted).
func (t *Tokens) Revoke(nodeID string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if h, ok := t.byNode[nodeID]; ok {
		delete(t.byHash, h)
		delete(t.byNode, nodeID)
	}
}
