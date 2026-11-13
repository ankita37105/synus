// Package connectors stores a user's connected accounts (Google, GitHub, remote
// MCP servers), runs their OAuth flows and hands short-lived access tokens to
// the connector tools. Tokens and secrets are envelope-encrypted at rest and
// never leave the hub.
package connectors

import (
	"context"
	"errors"
	"time"
)

// Connector types.
const (
	TypeGoogle = "google"
	TypeGitHub = "github"
	TypeMCP    = "mcp"
)

// Connector statuses.
const (
	StatusConnected = "connected"
	StatusExpired   = "expired"
	StatusError     = "error"
)

// MCP auth modes.
const (
	AuthNone   = "none"
	AuthBearer = "bearer"
	AuthHeader = "header"
	AuthOAuth  = "oauth"
)

// Token is a usable (already refreshed) OAuth access token.
type Token struct {
	AccessToken string
	Expiry      time.Time
	Scopes      []string
	Account     string
}

// Connector is the non-secret view of a connected account.
type Connector struct {
	ID, UserID, Type, Label, Status, Account string
	Scopes                                   []string
	MCPURL, MCPAuth                          string
	// MCPHeader is the header name used when MCPAuth is "header".
	MCPHeader string
	// CatalogID is the catalog entry the connector was created from (may be empty).
	CatalogID string
	// Private marks a zero-knowledge connector (sealed under a user-held key; keyd
	// only holds a short RAM lease while unlocked).
	Private   bool
	CreatedAt time.Time
}

// Service is what the connector tools consume.
type Service interface {
	List(ctx context.Context, userID string) ([]Connector, error)
	AccessToken(ctx context.Context, userID, connectorID string) (Token, error) // refreshes if needed
	MCPSecret(ctx context.Context, userID, connectorID string) (string, error)
	ByType(ctx context.Context, userID, typ string) ([]Connector, error)
	Audit(ctx context.Context, userID, connectorID, tool, taskID string)
}

// Errors.
var (
	ErrNotFound    = errors.New("connectors: not found")
	ErrExpired     = errors.New("connectors: connection expired, reconnect it")
	ErrWrongType   = errors.New("connectors: wrong connector type")
	ErrBadBlob     = errors.New("connectors: invalid encrypted blob")
	ErrBadState    = errors.New("connectors: invalid or expired oauth state")
	ErrDisabled    = errors.New("connectors: provider is not enabled on this hub")
	ErrInvalidArgs = errors.New("connectors: invalid arguments")
)

// Record is a connector row as persisted: the public fields plus the
// encrypted secret blob (see seal/open; AAD = user_id|connector_id).
type Record struct {
	Connector
	Blob      []byte
	UpdatedAt time.Time
}

// Pending is an in-flight OAuth authorization. Key is the sha256 hex of the
// state value; Blob is the encrypted payload (PKCE verifier, scopes, ...).
type Pending struct {
	Key       string
	UserID    string
	Blob      []byte
	ExpiresAt time.Time
}

// AuditEntry is one connector call; it never carries message bodies.
type AuditEntry struct {
	UserID, ConnectorID, Tool, TaskID string
	At                                time.Time
}

// Store persists connector state. Every method is scoped by user id.
// Implementations: internal/store (SQLite), internal/store/pg (Postgres),
// NewMemStore (tests).
type Store interface {
	// PutConnector inserts or replaces the row (user_id+id).
	PutConnector(ctx context.Context, r Record) error
	// UpdateConnector replaces an existing row only if its blob still equals
	// prevBlob. Every save seals with fresh random nonces, so the blob doubles
	// as a row version: a refresh that raced a delete or a reconnect cannot
	// resurrect or overwrite the row. ErrNotFound when the row is gone or changed.
	UpdateConnector(ctx context.Context, r Record, prevBlob []byte) error
	GetConnector(ctx context.Context, userID, id string) (Record, error) // ErrNotFound
	ListConnectors(ctx context.Context, userID string) ([]Record, error)
	DeleteConnector(ctx context.Context, userID, id string) error // ErrNotFound

	// PutPending stores a flow, purges expired rows and keeps at most
	// MaxPendingPerUser rows for the user (the oldest are dropped).
	PutPending(ctx context.Context, p Pending) error
	// TakePending atomically returns and removes the pending flow (ErrNotFound
	// if unknown or expired). Expired rows are purged opportunistically.
	TakePending(ctx context.Context, key string, now time.Time) (Pending, error)

	// PutClient/GetClient keep a dynamically registered OAuth client per
	// user + authorization server (blob encrypted, AAD user_id|client:server).
	PutClient(ctx context.Context, userID, server string, blob []byte) error
	GetClient(ctx context.Context, userID, server string) ([]byte, error) // ErrNotFound

	AddAudit(ctx context.Context, e AuditEntry) error
}

// MaxPendingPerUser caps in-flight OAuth authorizations per user.
const MaxPendingPerUser = 20

// PendingTTL is how long an OAuth authorization may stay in flight. Stores
// derive "now" for purging as p.ExpiresAt - PendingTTL.
const PendingTTL = 10 * time.Minute

// RefreshLocker is optionally implemented by stores shared by several hub
// replicas (Postgres). LockConnector blocks until it holds an exclusive,
// cross-process lock for the connector; unlock releases it. Token refreshes,
// reconnects and deletes of one connector are serialized through it so
// rotating refresh tokens are never spent twice.
type RefreshLocker interface {
	LockConnector(ctx context.Context, userID, id string) (unlock func(), err error)
}
