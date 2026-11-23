package vaultd

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Config is /etc/synus/vaultd.json (root:root 0644) plus optional extras.
type Config struct {
	AgentUID int   `json:"agent_uid"`
	LinkUID  int   `json:"link_uid"`
	CDPPorts []int `json:"cdp_ports"`
	// AgentExeAllow is accepted for old config files and ignored: the exe check needed CAP_SYS_PTRACE and was
	// replaced by the single-use approval token (PVAULT-NODE 3.3).
	AgentExeAllow []string `json:"agent_exe_allow,omitempty"`

	// Optional (defaults below).
	StateDir    string `json:"state_dir,omitempty"`
	Socket      string `json:"socket,omitempty"`
	SocketGroup string `json:"socket_group,omitempty"`
	// EnvJSON is a legacy secrets/env.json to import at start when the daemon can read it.
	EnvJSON string `json:"env_json,omitempty"`
	// VaultFP is the fingerprint of the user's vault signing key, passed by install.sh (--vault-fp). When set, the first
	// roster is accepted (and auto-confirmed) only if it is signed by that key (PVAULT-NODE 6.1).
	VaultFP string `json:"vault_fp,omitempty"`
	// ExecSocket is where approved commands are started (default /run/synus/vault-exec.sock).
	ExecSocket string `json:"exec_socket,omitempty"`
	// BrowserSocket is where the vault's own browser is started (default /run/synus/vault-browser.sock): systemd
	// socket activation runs `synus-vaultd browser-child` as synus-vault-browser per connection (PVAULT-NODE 3.8).
	BrowserSocket string `json:"browser_socket,omitempty"`
	// CDPOwnerStrict makes the agent-browser check also require proof that the listener's executable is a browser.
	// That needs /proc/<pid>/fd of another account (CAP_SYS_PTRACE), which the default unit does not grant: by default the
	// kernel's own record of the listening socket's owner uid (/proc/net/tcp) must equal agent_uid.
	CDPOwnerStrict bool `json:"cdp_owner_strict,omitempty"`
}

// Defaults.
const (
	DefaultConfigPath  = "/etc/synus/vaultd.json"
	DefaultStateDir    = "/var/lib/synus-vault"
	DefaultSocket      = "/run/synus/vault.sock"
	DefaultSocketGroup = "synus-agent-vault"
)

// LoadConfig reads and normalises the config file.
func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("parse %s: %w", path, err)
	}
	c.defaults()
	return c, nil
}

func (c *Config) defaults() {
	if c.StateDir == "" {
		c.StateDir = DefaultStateDir
	}
	if c.Socket == "" {
		c.Socket = DefaultSocket
	}
	if c.SocketGroup == "" {
		c.SocketGroup = DefaultSocketGroup
	}
	if c.ExecSocket == "" {
		c.ExecSocket = DefaultExecSocket
	}
	if c.BrowserSocket == "" {
		c.BrowserSocket = DefaultBrowserSocket
	}
	if len(c.CDPPorts) == 0 {
		c.CDPPorts = []int{9222, 0} // 0 = any unprivileged port, owner-verified (cdp.go)
	}
}

// Peer is the authenticated identity of a socket client (SO_PEERCRED).
type Peer struct {
	UID int
	PID int
}

// Request / Response are the socket envelopes (PVAULT-NODE 2).
type Request struct {
	V    int             `json:"v"`
	ID   string          `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

type Response struct {
	V      int      `json:"v"`
	ID     string   `json:"id"`
	OK     bool     `json:"ok"`
	Result any      `json:"result,omitempty"`
	Error  *RespErr `json:"error,omitempty"`
}

type RespErr struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Data    map[string]string `json:"data,omitempty"`
}

// Daemon is the op layer over a Store.
type Daemon struct {
	Cfg Config
	S   *Store
	Now func() time.Time

	// Test seams (production leaves them nil / false).
	AllowPrivate bool // http op: skip the private-address guard
	// ExecDial connects to the exec-child socket (systemd socket activation starts `synus-vaultd exec-child` as
	// the agent user per connection). nil = dial Cfg.ExecSocket. Tests use InProcessExecDial.
	ExecDial func(ctx context.Context) (net.Conn, error)
	// ExecTimeout caps one approved command (default 5 min).
	ExecTimeout time.Duration
	// BrowserDial connects to a fresh vault browser (nil = dial Cfg.BrowserSocket). Tests run a fake CDP behind it.
	BrowserDial func(ctx context.Context) (net.Conn, error)
	// CDPOwnerCheck verifies who listens on the agent's debugging port (nil = the /proc check on Linux, refusal elsewhere).
	CDPOwnerCheck func(host string, port int) (string, error)
	TLSConfig     *tls.Config // http op: extra roots for tests
	boot          string
	// Done is closed after a successful wipe so the process can exit.
	Done     chan struct{}
	doneOnce sync.Once

	mu        sync.Mutex
	approvals map[[32]byte]*approval
	rate      map[int]*rateWin
	fillRate  map[int]*rateWin
	recentLog map[string]time.Time // item id -> last successful login (legacy totp_fill alias); guarded by mu
}

type approval struct {
	labels  string // canonical: sorted lower labels joined with \x00
	argv    string
	bind    string // ExecBind.Digest: executable path+hash, cwd, file-argument hashes
	expires time.Time
}

type rateWin struct{ times []time.Time }

func (w *rateWin) allow(now time.Time, limit int) bool {
	cut := now.Add(-time.Minute)
	k := w.times[:0]
	for _, t := range w.times {
		if t.After(cut) {
			k = append(k, t)
		}
	}
	w.times = k
	if len(w.times) >= limit {
		return false
	}
	w.times = append(w.times, now)
	return true
}

// New opens the store and returns a Daemon.
func New(cfg Config) (*Daemon, error) {
	cfg.defaults()
	st, err := OpenStore(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	d := NewWithStore(cfg, st)
	d.sweepPending()
	return d, nil
}

// NewWithStore wraps an already opened store (tests).
func NewWithStore(cfg Config, st *Store) *Daemon {
	cfg.defaults()
	return &Daemon{Cfg: cfg, S: st, Now: time.Now, boot: newID(), Done: make(chan struct{}),
		approvals: map[[32]byte]*approval{}, rate: map[int]*rateWin{}, fillRate: map[int]*rateWin{}}
}

func (d *Daemon) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// Op sets by peer class (PVAULT-NODE 3).
var (
	agentOps = setOf("status", "list", "login", "fill", "totp_fill", "http", "exec_run", "save_login",
		"session_capture", "session_apply", "session_status")
	linkOps = setOf("status", "list", "pv_put", "pv_delete", "pv_roster", "pv_session_sync", "pv_peer", "pv_recover",
		"pv_state", "pv_sites", "pv_session_forget", "pv_health", "pull_outbox", "ack_outbox", "identity", "approval_issue", "wipe", "put_env", "delete_env")
	rootOps = setOf("status", "identity", "wipe", "trust_reset", "import_env", "put_env", "delete_env")
)

func setOf(s ...string) map[string]bool {
	m := map[string]bool{}
	for _, v := range s {
		m[v] = true
	}
	return m
}

// Allowed reports whether the peer uid may call op, and whether the peer is known at all.
func (d *Daemon) Allowed(p Peer) bool {
	return p.UID == 0 || p.UID == d.Cfg.AgentUID || p.UID == d.Cfg.LinkUID
}

func (d *Daemon) opAllowed(p Peer, op string) bool {
	if p.UID == d.Cfg.AgentUID && agentOps[op] {
		return true
	}
	if p.UID == d.Cfg.LinkUID && linkOps[op] {
		return true
	}
	return p.UID == 0 && rootOps[op]
}

// Handle executes one request. Callers must have checked d.Allowed(peer).
func (d *Daemon) Handle(ctx context.Context, p Peer, req Request) Response {
	resp := Response{V: 1, ID: req.ID}
	fail := func(code, msg string) Response {
		resp.OK = false
		resp.Error = &RespErr{Code: code, Message: msg}
		return resp
	}
	if req.V != 1 || req.Op == "" {
		return fail("bad_request", "bad envelope")
	}
	if !d.opAllowed(p, req.Op) {
		return fail("unauthorized_peer", "this peer may not call "+truncOp(req.Op))
	}
	if d.S.dead {
		return fail("internal", "vault was wiped")
	}
	if p.UID == d.Cfg.AgentUID && p.UID != 0 {
		d.mu.Lock()
		now := d.now()
		w := d.rate[p.UID]
		if w == nil {
			w = &rateWin{}
			d.rate[p.UID] = w
		}
		okAll := w.allow(now, 60)
		okFill := true
		if okAll && (req.Op == "login" || req.Op == "fill" || req.Op == "totp_fill") {
			fw := d.fillRate[p.UID]
			if fw == nil {
				fw = &rateWin{}
				d.fillRate[p.UID] = fw
			}
			okFill = fw.allow(now, loginRatePerMin)
		}
		d.mu.Unlock()
		if !okAll || !okFill {
			return fail("rate_limited", "too many requests")
		}
	}
	res, aud, err := d.dispatch(ctx, p, req)
	d.S.Audit(req.Op, p.UID, p.PID, aud.item, aud.label, aud.target, err == nil, auditCode(err))
	if err != nil {
		code, msg := codeOf(err)
		r := fail(code, msg)
		var ve *Error
		if errors.As(err, &ve) && len(ve.Data) > 0 {
			r.Error.Data = ve.Data
		}
		return r
	}
	resp.OK = true
	resp.Result = res
	return resp
}

func truncOp(s string) string {
	if len(s) > 32 {
		s = s[:32]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return '?'
		}
		return r
	}, s)
}

func auditCode(err error) string {
	if err == nil {
		return ""
	}
	c, _ := codeOf(err)
	return c
}

// auditInfo is what an op reports for the audit log: names and hosts only, never values.
type auditInfo struct{ item, label, target string }

type opFn func(ctx context.Context, d *Daemon, p Peer, args json.RawMessage, a *auditInfo) (any, error)

var opTable map[string]opFn

func init() {
	opTable = map[string]opFn{
		"status":            opStatus,
		"identity":          opIdentity,
		"list":              opList,
		"login":             opLogin,
		"fill":              opFillAlias, // old agents: now a login in the vault's own browser
		"totp_fill":         opTOTPFillAlias,
		"http":              opHTTP,
		"exec_run":          opExecRun,
		"approval_issue":    opApprovalIssue,
		"save_login":        opSaveLogin,
		"session_capture":   opSessionCapture,
		"session_apply":     opSessionApply,
		"session_status":    opSessionStatus,
		"pv_put":            opPVPut,
		"pv_delete":         opPVDelete,
		"pv_roster":         opPVRoster,
		"pv_session_sync":   opPVSessionSync,
		"pv_peer":           opPVPeer,
		"pv_recover":        opPVRecover,
		"pv_state":          opPVState,
		"pv_sites":          opPVSites,
		"pv_session_forget": opPVSessionForget,
		"pv_health":         opPVHealth,
		"pull_outbox":       opPullOutbox,
		"ack_outbox":        opAckOutbox,
		"wipe":              opWipe,
		"trust_reset":       opTrustReset,
		"import_env":        opImportEnv,
		"put_env":           opPutEnv,
		"delete_env":        opDeleteEnv,
	}
}

func (d *Daemon) dispatch(ctx context.Context, p Peer, req Request) (any, auditInfo, error) {
	var a auditInfo
	fn := opTable[req.Op]
	if fn == nil {
		return nil, a, errf("bad_request", "unknown op")
	}
	args := req.Args
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	res, err := fn(ctx, d, p, args, &a)
	return res, a, err
}

func decodeArgs(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return errf("bad_request", "arguments are not valid")
	}
	return nil
}

// sha256hex etc.
func tokenKey(tok string) [32]byte { return sha256.Sum256([]byte(tok)) }

func canonLabels(labels []string) string {
	l := make([]string, len(labels))
	for i, s := range labels {
		l[i] = strings.ToLower(strings.TrimSpace(s))
	}
	sort.Strings(l)
	return strings.Join(l, "\x00")
}
