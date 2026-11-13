package connectors

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// Key custody (docs/specs/KEYD.md). A Manager runs in one of three modes:
//
//   - legacy (New): the process holds the master key and seals/opens blobs
//     itself (v1 format). Used by tests and as the "in_process" fallback when
//     keyd cannot start.
//   - hub (NewWithCustody): the process holds no key. Blobs are wrapped and
//     unwrapped by keyd, and access tokens come from keyd per call; refresh
//     tokens never reach this process after the connect step.
//   - custodian (NewCustodian): runs inside keyd, with keyd's own sealer. It
//     owns refresh, revoke and lazy blob upgrades.

// Purposes understood by the sealer (mirrors the keyd allowlist).
const UseMCPCall = "mcp_call"

const (
	PurposeConnector        = "connector"
	PurposeConnectorClient  = "connector_client"
	PurposeConnectorPending = "connector_pending"
)

// Sealer wraps and unwraps encrypted blobs. prev (optional, Wrap only) is the
// object's current blob: keyd uses it to carry over a refresh token that a
// reconnect did not return and to keep zero-knowledge connectors sealed under
// their lease key. Unwrap returns a re-encrypted blob in upgrade when the
// stored one is in an old format (the caller stores it with a compare-and-swap).
type Sealer interface {
	Wrap(ctx context.Context, userID, purpose, objectID string, plaintext, prev []byte) ([]byte, error)
	Unwrap(ctx context.Context, userID, purpose, objectID string, blob []byte) (plaintext, upgrade []byte, err error)
}

// CustodyTokenReq asks the custodian for a short-lived credential.
type CustodyTokenReq struct {
	ConnectorID string
	NodeID      string // "" = hub (cloud chat)
	Tool        string
	Purpose     string // mcp_call | oauth_refresh | connector_test
	TaskID      string
}

// CustodyToken is a short-lived access token (or a static MCP secret).
type CustodyToken struct {
	Secret string
	Expiry time.Time
}

// Custody is the hub-side view of keyd.
type Custody interface {
	Sealer
	Token(ctx context.Context, userID string, req CustodyTokenReq) (CustodyToken, error)
	// Revoke asks the custodian to revoke the connector's grant at the provider.
	Revoke(ctx context.Context, userID, connectorID string) error
}

// Custodian is what keyd drives on the Manager that runs inside it.
type Custodian interface {
	// MintToken returns a usable credential (refreshing when needed): an OAuth
	// access token, a static MCP bearer/header secret, or "" for auth none.
	MintToken(ctx context.Context, userID, id string) (secret string, exp time.Time, err error)
	RevokeAtProvider(ctx context.Context, userID, id string) error
	// Touch opens the connector blob so an old-format blob is upgraded.
	Touch(ctx context.Context, userID, id string) error
	// ReplaceBlob serializes with refresh and replaces the blob with the one f
	// builds from the current row (compare-and-swap).
	ReplaceBlob(ctx context.Context, userID, id string, f func(rec Record) ([]byte, error)) error
}

// Use describes who is using a connector credential; it travels in the
// context from the entry point (hub MCP endpoint, cloud agent) down to the
// token request, so keyd can bind and audit the use.
type Use struct {
	NodeID  string
	Tool    string
	TaskID  string
	Purpose string
}

type useKey struct{}

// WithUse returns ctx carrying u. Fields already set in ctx are kept, so the
// outermost caller (the MCP endpoint knows the node) wins.
func WithUse(ctx context.Context, u Use) context.Context {
	cur := UseFrom(ctx)
	if cur.NodeID == "" {
		cur.NodeID = u.NodeID
	}
	if cur.Tool == "" {
		cur.Tool = u.Tool
	}
	if cur.TaskID == "" {
		cur.TaskID = u.TaskID
	}
	if cur.Purpose == "" {
		cur.Purpose = u.Purpose
	}
	return context.WithValue(ctx, useKey{}, cur)
}

// UseFrom returns the Use carried by ctx (zero value if none).
func UseFrom(ctx context.Context) Use {
	u, _ := ctx.Value(useKey{}).(Use)
	return u
}

// ErrKeyUnavailable means the key custodian could not be reached.
var ErrKeyUnavailable = errors.New("connectors: key service unavailable, try again shortly")

// ErrLocked means a zero-knowledge connector has no active lease.
var ErrLocked = errors.New("connectors: private connector is locked; unlock it first")

// legacySealer is the in-process v1 sealer (master key held by this process).
type legacySealer struct{ master []byte }

func (l legacySealer) Wrap(_ context.Context, userID, _, objectID string, pt, _ []byte) ([]byte, error) {
	return seal(l.master, userID, objectID, pt)
}

func (l legacySealer) Unwrap(_ context.Context, userID, _, objectID string, blob []byte) ([]byte, []byte, error) {
	pt, err := open(l.master, userID, objectID, blob)
	return pt, nil, err
}

// tokenCache keeps access tokens received from the custodian, per
// (user, connector), in hub memory only.
type tokenCache struct {
	mu sync.Mutex
	m  map[string]cachedToken
}

type cachedToken struct {
	tok Token
	exp time.Time // when to stop using it
}

const (
	tokenCacheMax = 1024
	// tokenCacheTTL bounds how long a token is reused. DEVIATION from KEYD.md
	// (which allows up to 1 h): short, and keyed per (user, connector, server,
	// tool), so every server/tool pair shows up in the credential-use log at
	// least once per window and a revoked connector stops working within seconds.
	tokenCacheTTL = 30 * time.Second
)

func (c *tokenCache) get(user, id string, now time.Time) (Token, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[user+"|"+id]
	if !ok || !now.Before(e.exp) {
		delete(c.m, user+"|"+id)
		return Token{}, false
	}
	t := e.tok
	t.Scopes = append([]string(nil), t.Scopes...)
	return t, true
}

func (c *tokenCache) put(user, id string, t Token, now time.Time) {
	exp := now.Add(tokenCacheTTL)
	if !t.Expiry.IsZero() && t.Expiry.Add(-45*time.Second).Before(exp) {
		exp = t.Expiry.Add(-45 * time.Second)
	}
	if !exp.After(now) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= tokenCacheMax {
		c.m = map[string]cachedToken{}
	}
	c.m[user+"|"+id] = cachedToken{tok: t, exp: exp}
}

// drop forgets every cached token of the connector (all servers and tools).
func (c *tokenCache) drop(user, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := user + "|" + id + "|"
	for k := range c.m {
		if strings.HasPrefix(k, prefix) {
			delete(c.m, k)
		}
	}
}

// tokenKey scopes a cache entry to the binding of the request.
func tokenKey(id string, u Use, suffix string) string {
	return id + "|" + u.NodeID + "|" + u.Tool + "|" + u.Purpose + suffix
}
