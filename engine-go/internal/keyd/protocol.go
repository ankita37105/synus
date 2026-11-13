// Package keyd implements synus-keyd, the hub's key-custody sidecar (see
// docs/specs/KEYD.md). It holds the master key and the per-user data keys,
// seals/opens every hub-held ciphertext and mints short-lived connector access
// tokens, so the web-facing hub process never sees the master key or an OAuth
// refresh token.
package keyd

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Protocol constants.
const (
	ProtocolVersion = 1
	MaxFrame        = 1 << 20
)

// Error codes (KEYD.md section 4).
const (
	CodeBadRequest    = "bad_request"
	CodePurposeDenied = "purpose_denied"
	CodeNotFound      = "not_found"
	CodeAuthFailed    = "auth_failed"
	CodeRateLimited   = "rate_limited"
	CodeLeaseMissing  = "lease_missing"
	CodeProvider      = "provider_error"
	CodeUnavailable   = "unavailable"
	CodeInternal      = "internal"
)

// Ops.
const (
	OpPing       = "ping"
	OpAuth       = "auth" // tcp transport only: first frame, carries the shared token
	OpWrap       = "wrap"
	OpUnwrap     = "unwrap"
	OpToken      = "token"
	OpRevoke     = "revoke"
	OpLeasePut   = "lease.put"
	OpLeaseGet   = "lease.get"
	OpLeaseDrop  = "lease.drop"
	OpLeaseState = "lease.status"
	OpZKEnable   = "zk.enable"
	OpZKDisable  = "zk.disable"
	OpDEKRotate  = "dek.rotate"
	OpStats      = "stats"
)

// Purposes (hard-coded allowlist, KEYD.md 4.1).
const (
	PurposeConnector        = "connector"
	PurposeConnectorClient  = "connector_client"
	PurposeConnectorPending = "connector_pending"
	PurposeHubKey           = "hubkey"
	PurposeAccountTOTP      = "account_totp"
	PurposeConnectorZK      = "connector_zk"
)

// Token purposes (what the credential is used for).
const (
	UseMCPCall       = "mcp_call"
	UseOAuthRefresh  = "oauth_refresh"
	UseConnectorTest = "connector_test"
)

// Request is one frame from a client.
type Request struct {
	V      int             `json:"v"`
	ID     string          `json:"id"`
	Op     string          `json:"op"`
	UserID string          `json:"user_id,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// Response is the reply to one Request.
type Response struct {
	V      int             `json:"v"`
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error is a protocol error; it is also the Go error returned by the Client.
type Error struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Detail       string `json:"detail,omitempty"` // machine hint: expired, not_found, wrong_type, disabled
	RetryAfterMS int    `json:"retry_after_ms,omitempty"`
}

func (e *Error) Error() string { return "keyd: " + e.Code + ": " + e.Message }

func errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// IsCode reports whether err is a keyd *Error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// WriteFrame writes a uint32 big-endian length followed by the JSON of v.
func WriteFrame(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > MaxFrame {
		return errors.New("keyd: frame too large")
	}
	buf := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(buf, uint32(len(b)))
	copy(buf[4:], b)
	_, err = w.Write(buf)
	return err
}

// ReadFrame reads one frame into v.
func ReadFrame(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > MaxFrame {
		return errors.New("keyd: bad frame length")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Argument and result shapes.
type (
	WrapArgs struct {
		Purpose   string `json:"purpose"`
		ObjectID  string `json:"object_id"`
		Plaintext []byte `json:"plaintext"`
		// Prev is the object's current blob (optional): used to carry over a
		// refresh token a reconnect did not return, and to keep zero-knowledge
		// objects sealed under their lease key.
		Prev []byte `json:"prev,omitempty"`
	}
	WrapResult struct {
		Blob []byte `json:"blob"`
	}
	UnwrapArgs struct {
		Purpose  string `json:"purpose"`
		ObjectID string `json:"object_id"`
		Blob     []byte `json:"blob"`
	}
	UnwrapResult struct {
		Plaintext []byte         `json:"plaintext"`
		Upgrade   *UpgradeResult `json:"upgrade,omitempty"`
	}
	UpgradeResult struct {
		Blob []byte `json:"blob"`
	}
	TokenArgs struct {
		ConnectorID string   `json:"connector_id"`
		NodeID      string   `json:"node_id"`
		Tool        string   `json:"tool"`
		Purpose     string   `json:"purpose"`
		TaskID      string   `json:"task_id,omitempty"`
		Scopes      []string `json:"scopes,omitempty"`
	}
	TokenResult struct {
		AccessToken string `json:"access_token"`
		ExpiresAt   int64  `json:"expires_at"` // unix seconds
		TokenType   string `json:"token_type"`
	}
	ConnectorArgs struct {
		ConnectorID string `json:"connector_id"`
	}
	LeasePutArgs struct {
		ConnectorID string `json:"connector_id"`
		DEK         []byte `json:"dek"`
		TTLs        int    `json:"ttl_s"`
		Source      string `json:"source"`
	}
	LeaseResult struct {
		ExpiresAt int64  `json:"expires_at"`
		Active    bool   `json:"active"`
		DEK       []byte `json:"dek,omitempty"`
		Source    string `json:"source,omitempty"`
	}
	ZKArgs struct {
		ConnectorID string `json:"connector_id"`
		DEK         []byte `json:"dek,omitempty"`
		TTLs        int    `json:"ttl_s,omitempty"`
	}
	PingResult struct {
		Isolation string `json:"isolation"`
		M1        bool   `json:"m1"`
		Version   string `json:"version"`
	}
	RotateResult struct {
		DEKVer int `json:"dek_ver"`
	}
	Stats struct {
		Isolation   string `json:"isolation"`
		V1Remaining int    `json:"v1_remaining"`
		DEKs        int    `json:"deks"`
		UptimeS     int64  `json:"uptime_s"`
		AuditDrops  int64  `json:"audit_drops"`
		Leases      int    `json:"leases"`
		KEKMode     string `json:"kek_mode,omitempty"`
		Legacy      bool   `json:"legacy,omitempty"`
	}
)
