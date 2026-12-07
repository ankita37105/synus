package contracts

import (
	"context"
	"fmt"
)

// Private Vault persistence contract (docs/specs/PVAULT-API.md). The hub only
// ever stores ciphertext, public keys and bookkeeping: nothing here can hold a
// plaintext secret. Timestamps are unix seconds (0 = unset).
//
// Stores expose this through the optional PVaultProvider interface (type
// assertion on Deps.Store, same pattern as httpapi/accountstore).

// PVaultProvider is implemented by stores that can host the vault tables
// (SQLite creates them lazily, Postgres migration 013).
type PVaultProvider interface {
	PVault(ctx context.Context) (PVaultStore, error)
}

// Lock states of pv_state.lock_state.
const (
	PVLockOK       = "ok"
	PVLockReverify = "reverify"
)

// Scopes of pv_session_open.
const (
	PVScopeOpen   = "open"
	PVScopeEnroll = "enroll"
)

// Grant states.
const (
	PVGrantQueued  = "queued"
	PVGrantApplied = "applied"
	PVGrantFailed  = "failed"
)

// PVGrantRekeyPending marks a grant whose item key was rotated: its sealed_ik
// is stale and the browser must re-grant before anything is pushed.
const PVGrantRekeyPending = "rekey_pending"

// Recovery states.
const (
	PVRecPending   = "pending"
	PVRecReady     = "ready"
	PVRecFailed    = "failed"
	PVRecCancelled = "cancelled"
)

// Limits (PVAULT-API 3, 7).
const (
	PVMaxItems       = 500
	PVMaxDevices     = 10
	PVMaxNodeWraps   = 2
	PVMaxInbox       = 500
	PVMaxInboxBytes  = 256 << 10
	PVMaxPeer        = 500 // queued peer deliveries per target node
	// A pv.peer box is one login (a few KiB): the sealed text is capped at 64 KiB of ciphertext, the same limit the
	// node enforces when it opens one. PVMaxPeerSealed is that cap as unpadded base64 characters.
	PVMaxPeerBytes  = 64 << 10
	PVMaxPeerSealed = (PVMaxPeerBytes*4 + 2) / 3
	PVPeerKeep       = 30 * 24 * 3600
	PVTombstoneKeep  = 30 * 24 * 3600
	PVHandshakeKeep  = 3600
	PVMaxCT          = 64 << 10
	PVMaxCTSession   = 1 << 20
	PVWrappedIKBytes = 73
)

// ErrPVLimit is returned when a per-user cap (items, devices, inbox rows,
// node wraps) would be exceeded.
var ErrPVLimit = fmt.Errorf("%w: vault limit reached", ErrConflict)

// ErrPVHandshakeUsed is returned by PVUseHandshake when the row was already used.
var ErrPVHandshakeUsed = fmt.Errorf("%w: handshake already used", ErrConflict)

// PVVersionConflict is the optimistic-lock failure of an item write.
type PVVersionConflict struct{ Current int64 }

func (e *PVVersionConflict) Error() string {
	return fmt.Sprintf("store: item version conflict (current %d)", e.Current)
}

// Is makes errors.Is(err, ErrConflict) true.
func (e *PVVersionConflict) Is(target error) bool { return target == ErrConflict }

// PVState is the per-user vault row.
type PVState struct {
	UserID     string
	LockState  string
	LockReason string
	LockedAt   int64
	Strict     bool
	SignPub    string // B64 Ed25519
	InboxPub   string // B64 X25519
	Roster     string
	RosterSig  string
	RosterTS   int64
	CreatedAt  int64
	UpdatedAt  int64
}

// PVKeywrap is a wrapped UVK (ciphertext only).
type PVKeywrap struct {
	ID         string
	Kind       string // passphrase | passkey | recovery | node
	Label      string
	Params     string // JSON text
	WrappedUVK string // B64
	CreatedAt  int64
}

// PVDevice is a trusted browser's public key.
type PVDevice struct {
	ID         string
	Name       string
	PubSPKI    string // B64 of the 91-byte SPKI DER
	CreatedAt  int64
	LastUsedAt int64
	RevokedAt  int64
}

// PVItem is one encrypted item. Tombstones have Deleted=true and no ciphertext.
type PVItem struct {
	ID        string
	Type      string
	Version   int64
	CT        []byte
	WrappedIK string
	Size      int
	BlindSite string
	Sites     []string
	Deleted   bool
	DeletedAt int64
	CreatedAt int64
	UpdatedAt int64
}

// PVGrant is a sealed item key for one node plus its delivery state.
type PVGrant struct {
	ItemID         string
	NodeID         string
	SealedIK       string
	State          string
	AppliedVersion int64
	Error          string
	UpdatedAt      int64
}

// PVNodeKey is the vault public key a node reported with pv.hello.
type PVNodeKey struct {
	NodeID    string
	VaultPub  string
	FP        string
	UpdatedAt int64
}

// PVInboxItem is a sealed message from a node to the user.
type PVInboxItem struct {
	ID        string
	NodeID    string
	Sealed    string
	CreatedAt int64
}

// PVPeerItem is a sealed node-to-node delivery waiting for its target node
// (docs/specs/PVAULT-NODE.md pv.peer). Sealed to the target's vault key: the hub
// cannot open it.
type PVPeerItem struct {
	ID        string
	FromNode  string
	ToNode    string
	Sealed    string
	CreatedAt int64
}

// PVOpen is a session's vault-open flag.
type PVOpen struct {
	SessionID string
	UserID    string
	Scope     string
	OpenUntil int64
	DeviceID  string
}

// PVHandshake is one open-the-vault challenge.
type PVHandshake struct {
	ID        string
	UserID    string
	SessionID string
	DeviceID  string
	Challenge string
	Origin    string
	CreatedAt int64
	ExpiresAt int64
	Used      bool
	UsedAt    int64
	SigHash   string
}

// PVRecovery is the hub bookkeeping of a server-side recovery request.
type PVRecovery struct {
	ID            string
	NodeID        string
	Status        string
	SealedRequest string
	SealedUVK     string
	AttemptsLeft  int
	ReadyAt       int64
	CancelHash    string
	CreatedAt     int64
	ResolvedAt    int64
}

// PVSetup is the atomic first-time initialisation.
type PVSetup struct {
	State   PVState
	Device  PVDevice
	Keywrap PVKeywrap
}

// PVItemWrite is an upsert request; ExpectVersion 0 creates.
type PVItemWrite struct {
	ID            string
	Type          string
	ExpectVersion int64
	CT            []byte
	WrappedIK     string
	BlindSite     string
	Sites         []string
	Now           int64
}

// PVItemWriteResult carries the stored item plus whether the item key changed.
type PVItemWriteResult struct {
	Item       PVItem
	IKChanged  bool
	GrantNodes []string // nodes holding a grant, to push pv.put to
}

// PVaultStore is the vault persistence seam. Every method is user-scoped;
// absent rows return ErrNotFound.
type PVaultStore interface {
	// ---- state ----
	PVGetState(ctx context.Context, userID string) (PVState, error)
	// PVSetupVault creates state + first device + first keywrap atomically;
	// ErrConflict when the vault already exists.
	PVSetupVault(ctx context.Context, s PVSetup) error
	PVSetStrict(ctx context.Context, userID string, strict bool, now int64) error
	// PVLockVault sets lock_state=reverify, records the reason and deletes all
	// the user's open rows (one transaction).
	PVLockVault(ctx context.Context, userID, reason string, now int64) error
	// PVResetVault deletes the user's whole vault (state, key wraps, devices, items and
	// their grants, open rows, handshakes, recoveries, inbox, roster) in one transaction
	// and returns how many live items went. Server-reported node keys, saved-session
	// health and site policy are separate bookkeeping and stay.
	PVResetVault(ctx context.Context, userID string) (items int, err error)
	// PVUnlockVault sets lock_state=ok.
	PVUnlockVault(ctx context.Context, userID string, now int64) error

	// ---- keywraps ----
	PVListKeywraps(ctx context.Context, userID string) ([]PVKeywrap, error)
	// PVPutKeywrap inserts kw. kind=recovery replaces any existing recovery
	// wrap; kind=node is capped at PVMaxNodeWraps (ErrPVLimit). Duplicate id: ErrConflict.
	PVPutKeywrap(ctx context.Context, userID string, kw PVKeywrap) error
	// PVDeleteKeywrap removes the wrap unless it would leave zero wraps of
	// kind passphrase/passkey/recovery (ErrConflict then).
	PVDeleteKeywrap(ctx context.Context, userID, id string) error

	// ---- devices ----
	// PVAddDevice inserts d; at most PVMaxDevices active (ErrPVLimit).
	PVAddDevice(ctx context.Context, userID string, d PVDevice) error
	PVListDevices(ctx context.Context, userID string) ([]PVDevice, error)
	PVGetDevice(ctx context.Context, userID, id string) (PVDevice, error)
	// PVRevokeDevice sets revoked_at and deletes the device's open rows.
	PVRevokeDevice(ctx context.Context, userID, id string, now int64) error
	PVTouchDevice(ctx context.Context, userID, id string, now int64) error

	// ---- items ----
	PVGetItem(ctx context.Context, userID, id string) (PVItem, error) // includes tombstones
	// PVListItems lists live items of typ ("" = all); with since>0 also the
	// tombstones changed after since.
	PVListItems(ctx context.Context, userID, typ string, since int64) ([]PVItem, error)
	PVWriteItem(ctx context.Context, userID string, w PVItemWrite) (PVItemWriteResult, error)
	// PVDeleteItem tombstones the item (version check) and removes its grants;
	// it returns the nodes that held a grant.
	PVDeleteItem(ctx context.Context, userID, id string, expectVersion, now int64) (nodes []string, tombstoneVersion int64, err error)

	// ---- grants ----
	// PVPutGrant upserts the grant as queued (clears error, stores sealed_ik).
	// The item must exist, be live and have version == sealedForVersion (the
	// version the browser sealed for): ErrConflict otherwise.
	PVPutGrant(ctx context.Context, userID string, g PVGrant, sealedForVersion, now int64) error
	PVListGrants(ctx context.Context, userID string) ([]PVGrant, error)
	PVGrantsForItem(ctx context.Context, userID, itemID string) ([]PVGrant, error)
	PVGrantsForNode(ctx context.Context, userID, nodeID string) ([]PVGrant, error)
	PVDeleteGrant(ctx context.Context, userID, itemID, nodeID string) error
	PVSetGrantState(ctx context.Context, userID, itemID, nodeID, state string, appliedVersion int64, errText string, now int64) error

	// ---- node keys, roster ----
	PVUpsertNodeKey(ctx context.Context, userID string, k PVNodeKey) error
	PVListNodeKeys(ctx context.Context, userID string) ([]PVNodeKey, error)
	// PVSetRoster stores the roster only when ts is greater than the stored one.
	PVSetRoster(ctx context.Context, userID, roster, sig string, ts, now int64) error

	// ---- inbox ----
	// PVInboxPut is an idempotent upsert by (user,id); ErrPVLimit past the cap.
	PVInboxPut(ctx context.Context, userID string, it PVInboxItem) error
	PVInboxList(ctx context.Context, userID string) ([]PVInboxItem, error)
	PVInboxDelete(ctx context.Context, userID, id string) error

	// ---- peer deliveries (node to node, via the hub) ----
	// PVPeerPut is an idempotent upsert by (user,to_node,id). Rows older than
	// PVPeerKeep are dropped first; ErrPVLimit past PVMaxPeer rows for the target.
	PVPeerPut(ctx context.Context, userID string, it PVPeerItem) error
	// PVPeerList returns up to limit rows for the target, oldest first.
	PVPeerList(ctx context.Context, userID, toNode string, limit int) ([]PVPeerItem, error)
	PVPeerDelete(ctx context.Context, userID, toNode, id string) error

	// ---- open flags ----
	PVSetOpen(ctx context.Context, o PVOpen) error
	PVGetOpen(ctx context.Context, sessionID string) (PVOpen, error)
	PVDeleteOpen(ctx context.Context, sessionID string) error

	// ---- handshakes ----
	PVCreateHandshake(ctx context.Context, h PVHandshake) error
	PVGetHandshake(ctx context.Context, userID, id string) (PVHandshake, error)
	// PVUseHandshake is the atomic single use: it returns ErrPVHandshakeUsed
	// when the row had already been used.
	PVUseHandshake(ctx context.Context, userID, id string, usedAt int64, sigHash string) error

	// ---- recoveries ----
	PVCreateRecovery(ctx context.Context, userID string, r PVRecovery) error
	PVLatestRecovery(ctx context.Context, userID string) (PVRecovery, error)
	PVGetRecovery(ctx context.Context, userID, id string) (PVRecovery, error)
	PVUpdateRecovery(ctx context.Context, userID, id, status, sealedUVK string, attemptsLeft int, readyAt, now int64) error

	// ---- maintenance ----
	// PVCleanup deletes handshakes older than an hour, tombstones older than
	// 30 days and expired open rows.
	PVCleanup(ctx context.Context, now int64) error
}

// ---- saved-session health, single-session sites, background refresh ----
//
// Optional: stores implement PVSessionStore next to PVaultStore (type assertion on
// the value PVault returns). Everything is keyed by the NODE origin hash
// (base64url SHA-256("pv1|site|" || normOrigin), PVAULT-NODE 3.5), the only site
// id servers know; the hub learns no origin, cookie or label from it.

// Session health states (as computed by synus-vaultd).
const (
	PVSessFresh    = "fresh"
	PVSessExpiring = "expiring"
	PVSessExpired  = "expired"
)

// Background refresh states.
const (
	PVRefreshRunning = "running"
	PVRefreshOK      = "ok"
	PVRefreshFailed  = "failed"
)

// PVRefreshGap is the least time between two background refreshes of one site.
const PVRefreshGap = 6 * 3600

// PVSessionHealth is one saved session on one server.
type PVSessionHealth struct {
	NodeID     string
	BlindSite  string
	Status     string
	CapturedAt int64
	UpdatedAt  int64
}

// PVSite is the policy of one site (only single-session sites are stored).
type PVSite struct {
	BlindSite     string
	SingleSession bool
	OwnerNode     string
	UpdatedAt     int64
}

// PVRefresh is the latest background refresh attempt of one site.
type PVRefresh struct {
	BlindSite string
	NodeID    string
	TaskID    string
	State     string
	Error     string
	StartedAt int64
	UpdatedAt int64
}

// PVSessionStore persists session health, site policy and refresh bookkeeping.
type PVSessionStore interface {
	// PVReplaceSessionHealth replaces every health row of (user, node).
	PVReplaceSessionHealth(ctx context.Context, userID, nodeID string, rows []PVSessionHealth, now int64) error
	PVListSessionHealth(ctx context.Context, userID string) ([]PVSessionHealth, error)
	// PVDeleteSessionHealth removes the site's rows of every node and its refresh row.
	PVDeleteSessionHealth(ctx context.Context, userID, blindSite string) error

	PVListSites(ctx context.Context, userID string) ([]PVSite, error)
	// PVPutSite upserts the site; SingleSession=false deletes it.
	PVPutSite(ctx context.Context, userID string, s PVSite, now int64) error

	// PVBeginRefresh atomically records a new attempt (state running) unless the
	// previous one started less than minGap seconds ago; then ok=false and
	// retryAfter says how many seconds remain.
	PVBeginRefresh(ctx context.Context, userID, blindSite, nodeID string, now, minGap int64) (ok bool, retryAfter int64, err error)
	// PVFinishRefresh sets state (ok/failed), error text and the task id.
	PVFinishRefresh(ctx context.Context, userID, blindSite, taskID, state, errText string, now int64) error
	PVListRefresh(ctx context.Context, userID string) ([]PVRefresh, error)
}
