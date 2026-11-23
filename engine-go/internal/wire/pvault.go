package wire

// Private Vault link frames (docs/specs/PVAULT-NODE.md section 1). The hub only
// relays ciphertext and public material. A node advertises CapPVault in
// hello.caps; the hub sends no pv.* frame to a node without it.

// CapPVault is the capability a node with synus-vaultd advertises.
const CapPVault = "pvault"

// Hub to node.
const (
	FramePVRoster        = "pv.roster"
	FramePVInboxPub      = "pv.inbox_pub"
	FramePVPut           = "pv.put"
	FramePVDelete        = "pv.delete"
	FramePVSessionSync   = "pv.session_sync" // both directions (different data)
	FramePVRecover       = "pv.recover"
	FramePVSites         = "pv.sites"          // single-session site rules: {"sites":[PVSiteRule]}
	FramePVSessionForget = "pv.session_forget" // {"origin_blind"}
	FramePVPeer          = "pv.peer"           // both directions (different data): sealed node-to-node login delivery
	FramePVTrust         = "pv.trust"          // PVTrustData: browser-signed confirmation of the node's pending signing key
)

// Node to hub.
const (
	FramePVHello          = "pv.hello"
	FramePVState          = "pv.state"
	FramePVAck            = "pv.ack"
	FramePVInbox          = "pv.inbox"
	FramePVRecoverResult  = "pv.recover_result"
	FramePVSessions       = "pv.sessions"        // saved-session health (PVSessionsReport)
	FramePVRefreshRequest = "pv.refresh_request" // an expired session could be refreshed (PVRefreshRequest)
)

// PVRosterData is the pv.roster frame body.
type PVRosterData struct {
	Roster  string `json:"roster"`
	Sig     string `json:"sig"`
	SignPub string `json:"sign_pub"`
}

// PVInboxPubData is the pv.inbox_pub frame body.
type PVInboxPubData struct {
	InboxPub string `json:"inbox_pub"`
}

// PVPutData is the pv.put frame body.
type PVPutData struct {
	UserID    string   `json:"user_id"`
	ItemID    string   `json:"item_id"`
	Version   int64    `json:"version"`
	Type      string   `json:"type"`
	CT        string   `json:"ct"`
	SealedIK  string   `json:"sealed_ik"`
	BlindSite string   `json:"blind_site,omitempty"`
	Sites     []string `json:"sites,omitempty"`
}

// PVDeleteData is the pv.delete frame body.
type PVDeleteData struct {
	UserID  string `json:"user_id"`
	ItemID  string `json:"item_id"`
	Version int64  `json:"version"`
}

// PVSessionSyncOut is the hub-to-node pv.session_sync body.
type PVSessionSyncOut struct {
	OriginBlind string `json:"origin_blind"`
	FromNode    string `json:"from_node"`
	CapturedAt  int64  `json:"captured_at"`
	Sealed      string `json:"sealed"`
}

// PVSessionSyncIn is the node-to-hub pv.session_sync body.
type PVSessionSyncIn struct {
	OriginBlind string `json:"origin_blind"`
	To          []struct {
		NodeID string `json:"node_id"`
		Sealed string `json:"sealed"`
	} `json:"to"`
	CapturedAt int64 `json:"captured_at"`
}

// PVRecoverData is the hub-to-node pv.recover body.
type PVRecoverData struct {
	Action        string `json:"action"` // set_pin | start | poll | cancel
	RecoveryID    string `json:"recovery_id,omitempty"`
	SealedRequest string `json:"sealed_request,omitempty"`
	NodeWrap      string `json:"node_wrap,omitempty"`
	// Ts and Sig authenticate set_pin: an Ed25519 signature by the user's vault signing key (PVAULT-NODE 6).
	Ts  int64  `json:"ts,omitempty"`
	Sig string `json:"sig,omitempty"`
}

// PVTrustData is the hub-to-node pv.trust body: Sig = Ed25519 by the vault signing key over
// "pv1|trust|"+node_id+"|"+node_vault_fp+"|"+ts (PVAULT-NODE 6.1).
type PVTrustData struct {
	Ts  int64  `json:"ts"`
	Sig string `json:"sig"`
}

// PVRecoverResult is the node-to-hub pv.recover_result body.
type PVRecoverResult struct {
	RecoveryID   string `json:"recovery_id"`
	Status       string `json:"status"` // pending | ready | failed | cancelled
	ReadyAt      int64  `json:"ready_at,omitempty"`
	AttemptsLeft *int   `json:"attempts_left,omitempty"`
	SealedUVK    string `json:"sealed_uvk,omitempty"`
	Code         string `json:"code,omitempty"`
}

// PVHello is the node-to-hub pv.hello body.
type PVHello struct {
	VaultPub  string `json:"vault_pub"`
	FP        string `json:"fp"`
	VaultdVer string `json:"vaultd_version"`
	RosterTS  int64  `json:"roster_ts"`
}

// PVState is the node-to-hub pv.state body.
type PVState struct {
	Items []struct {
		ItemID  string `json:"item_id"`
		Version int64  `json:"version"`
	} `json:"items"`
	RosterTS int64 `json:"roster_ts"`
	// Sessions is the health report (status per origin hash, no cookie data).
	Sessions *PVSessionsReport `json:"sessions,omitempty"`
	// SiteRules is how many single-session rules the node holds; the hub resends pv.sites only when it has
	// rules to give or the node holds stale ones.
	SiteRules int `json:"site_rules,omitempty"`
}

// PVSessionsReport is the node-to-hub pv.sessions body (and pv.state.sessions).
type PVSessionsReport struct {
	Fresh    int `json:"fresh"`
	Expiring int `json:"expiring"`
	Expired  int `json:"expired"`
	Items    []struct {
		OriginBlind string `json:"origin_blind"`
		Status      string `json:"status"`
		CapturedAt  int64  `json:"captured_at"`
	} `json:"items"`
}

// PVRefreshRequest is the node-to-hub pv.refresh_request body. origin and label reach the hub
// only here, to build the background task goal; the hub checks sha256 against origin_blind.
type PVRefreshRequest struct {
	OriginBlind string `json:"origin_blind"`
	Origin      string `json:"origin"`
	Label       string `json:"label"`
}

// PVSiteRule is one entry of the hub-to-node pv.sites body.
type PVSiteRule struct {
	OriginBlind   string `json:"origin_blind"`
	SingleSession bool   `json:"single_session"`
	OwnerNode     string `json:"owner_node"`
	OwnerName     string `json:"owner_name"`
}

// PVSitesData is the pv.sites body.
type PVSitesData struct {
	Sites []PVSiteRule `json:"sites"`
}

// PVSessionForgetData is the pv.session_forget body.
type PVSessionForgetData struct {
	OriginBlind string `json:"origin_blind"`
}

// PVAck is the node's answer to every hub pv.* frame.
type PVAck struct {
	RefID   string `json:"ref_id"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Code    string `json:"code,omitempty"`
	ItemID  string `json:"item_id,omitempty"`
	Version int64  `json:"version,omitempty"`
}

// PVInbox is the node-to-hub pv.inbox body.
type PVInbox struct {
	ID     string `json:"id"`
	Sealed string `json:"sealed"`
}

// PVPeerIn is the node-to-hub pv.peer body: one sealed message for another node of the same user.
type PVPeerIn struct {
	ID     string `json:"id"`
	ToNode string `json:"to_node"`
	Sealed string `json:"sealed"`
}

// PVPeerOut is the hub-to-node pv.peer body.
type PVPeerOut struct {
	ID        string `json:"id"`
	FromNode  string `json:"from_node"`
	CreatedAt int64  `json:"created_at"`
	Sealed    string `json:"sealed"`
}
