package provision

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/synus/hub/internal/contracts"
)

// Errors surfaced to the HTTP layer.
var (
	ErrNoPending           = errors.New("provision: no pending connection for this node (credentials expired?)")
	ErrAlreadyConfirmed    = errors.New("provision: this node's install was already confirmed and is running")
	ErrFingerprintMismatch = errors.New("provision: fingerprint does not match the host key shown")
	ErrNoScript            = errors.New("provision: install script unavailable")
	ErrBadCredentials      = errors.New("provision: invalid credentials")
	ErrUnreachable         = errors.New("provision: could not reach the SSH server")
	// ErrInstallRunning is returned by Repair when an install for the node is already running.
	ErrInstallRunning = errors.New("provision: an install for this server is already running")
	// ErrNoPinnedKey is returned by Repair when the node has no pinned host key
	// (a join-token node: it can only be repaired through its link or the one-line command).
	ErrNoPinnedKey = errors.New("provision: this server has no pinned SSH host key")
)

var (
	errHostKeyCaptured = errors.New("host key captured")
	usernamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
	argSafe            = regexp.MustCompile(`^[A-Za-z0-9._~:/@+=-]{1,300}$`)
)

// Defaults for Config.
const (
	DefaultInstallTimeout = 45 * time.Minute
	DefaultKeepAlive      = 20 * time.Second
	DefaultWaitOnline     = 3 * time.Minute
)

// Config configures a Provisioner.
type Config struct {
	AllowPrivate   bool          // dev only: skip the SSRF deny-list
	Resolver       Resolver      // nil = system resolver
	DialTimeout    time.Duration // default 10s
	CredTTL        time.Duration // how long credentials may wait for host confirmation (default 10m)
	WaitOnline     time.Duration // how long to wait for the node to connect after install (default 3m)
	PublicURL      string        // hub base URL handed to the installer
	PollOnlineEach time.Duration // default 2s
	// InstallTimeout bounds the installer session itself (default 45m, above the
	// node-side step timeouts). The whole job can take InstallTimeout+WaitOnline,
	// so the Queue's per-job timeout must be at least JobTimeout().
	InstallTimeout time.Duration
	// KeepAlive is the interval of SSH keepalive requests on the install
	// connection (default 20s). A connection that misses 3 in a row is closed.
	KeepAlive time.Duration
}

// JobTimeout is the longest an install job can legitimately run with cfg; a
// Queue must not cut jobs off earlier.
func (c Config) JobTimeout() time.Duration {
	c = c.withDefaults()
	return c.InstallTimeout + c.WaitOnline + 2*time.Minute
}

func (c Config) withDefaults() Config {
	if c.DialTimeout <= 0 {
		c.DialTimeout = 10 * time.Second
	}
	if c.CredTTL <= 0 {
		c.CredTTL = 10 * time.Minute
	}
	if c.WaitOnline <= 0 {
		c.WaitOnline = DefaultWaitOnline
	}
	if c.PollOnlineEach <= 0 {
		c.PollOnlineEach = 2 * time.Second
	}
	if c.InstallTimeout <= 0 {
		c.InstallTimeout = DefaultInstallTimeout
	}
	if c.KeepAlive <= 0 {
		c.KeepAlive = DefaultKeepAlive
	}
	return c
}

// Hooks connect the provisioner to the rest of the hub without importing it.
type Hooks struct {
	// Emit publishes a node_status event (phase and/or log_line, already redacted).
	Emit func(userID, nodeID, phase, logLine string)
	// SetStatus changes the node's status (installing, error, ...).
	SetStatus func(ctx context.Context, userID, nodeID, status string) error
	// IssueJoinToken mints a single-use join token for the node.
	IssueJoinToken func(ctx context.Context, userID, nodeID string) (string, error)
	// Script returns the install script (already templated for this hub).
	Script func() ([]byte, error)
	// NodeOnline reports whether the node's link has connected (optional).
	NodeOnline func(ctx context.Context, userID, nodeID string) bool
	// Report records an install outcome for the node row (optional; wire it to
	// Store.SetInstallReport). It is called once when a job fails
	// (Failed=true, Error="<code>: <message>", LogTail = redacted last 200 lines
	// of output) and when the link came up but the installer said the agent is
	// missing (Failed=false, Error="agent_missing: ..."). Everything is redacted.
	Report func(ctx context.Context, userID, nodeID string, r contracts.InstallReport)
}

// Target is where to connect.
type Target struct {
	Host     string
	Port     int
	Username string
}

// Credentials are held in memory only. Probe/Repair take ownership of the
// slices and zero them when they are discarded.
type Credentials struct {
	Password   []byte // SSH login password (also used for sudo unless SudoPassword is set)
	PrivateKey []byte
	Passphrase []byte
	// SudoPassword is the sudo password for a non-root user who logs in with a
	// key (or whose sudo password differs from the login password).
	SudoPassword []byte
}

func (c *Credentials) wipe() {
	for _, b := range [][]byte{c.Password, c.PrivateKey, c.Passphrase, c.SudoPassword} {
		for i := range b {
			b[i] = 0
		}
	}
	c.Password, c.PrivateKey, c.Passphrase, c.SudoPassword = nil, nil, nil, nil
}

// sudoPassword is the password to feed to `sudo -S` (nil = none).
func (c *Credentials) sudoPassword() []byte {
	if len(c.SudoPassword) > 0 {
		return c.SudoPassword
	}
	return c.Password
}

// HostKey describes the SSH host key captured by a probe.
type HostKey struct {
	Fingerprint string // "SHA256:..."
	Type        string // e.g. "ssh-ed25519", "ecdsa-sha2-nistp256", "ssh-rsa"
	// KeygenCommand is the command the user can run on the server to print the
	// same fingerprint and compare it.
	KeygenCommand string
}

// keygenCommand is the ssh-keygen command that prints the fingerprint of the
// sshd host key of the given type.
func keygenCommand(keyType string) string {
	name := ""
	switch {
	case keyType == ssh.KeyAlgoED25519:
		name = "ed25519"
	case strings.HasPrefix(keyType, "ecdsa-"):
		name = "ecdsa"
	case keyType == ssh.KeyAlgoRSA:
		name = "rsa"
	case keyType == ssh.KeyAlgoDSA:
		name = "dsa"
	default:
		return "for f in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf \"$f\"; done"
	}
	return "ssh-keygen -lf /etc/ssh/ssh_host_" + name + "_key.pub"
}

func hostKeyInfo(k ssh.PublicKey) HostKey {
	return HostKey{Fingerprint: fingerprintOf(k), Type: k.Type(), KeygenCommand: keygenCommand(k.Type())}
}

// RepairOptions tune a Repair run.
type RepairOptions struct {
	Install contracts.InstallOpts
	// Reregister passes --reregister: replace the server's registration with a
	// fresh join token (needed when it is registered with a stale or other hub).
	Reregister bool
}

type pending struct {
	userID, nodeID string
	target         Target
	ip             net.IP
	hostKey        HostKey // pinned key (Fingerprint is what dials compare against)
	creds          Credentials
	timer          *time.Timer
	opts           contracts.InstallOpts
	reregister     bool
}

// Provisioner runs the two-step (probe, confirm+install) SSH flow, and repairs
// over an already pinned host key.
type Provisioner struct {
	cfg    Config
	hooks  Hooks
	queue  Queue
	policy HostPolicy

	mu      sync.Mutex
	pending map[string]*pending // nodeID -> waiting for confirmation
	running map[string]context.CancelFunc
	closed  bool
}

// New builds a Provisioner. queue may be nil (a small GoQueue is created).
func New(cfg Config, hooks Hooks, queue Queue) *Provisioner {
	cfg = cfg.withDefaults()
	if queue == nil {
		queue = NewGoQueue(4, cfg.JobTimeout())
	}
	return &Provisioner{
		cfg: cfg, hooks: hooks, queue: queue,
		policy:  HostPolicy{AllowPrivate: cfg.AllowPrivate, Resolver: cfg.Resolver},
		pending: map[string]*pending{},
		running: map[string]context.CancelFunc{},
	}
}

// Policy exposes host validation so handlers can reject a host before probing.
func (p *Provisioner) Policy() HostPolicy { return p.policy }

// PendingCount is the number of credential sets currently held in memory.
func (p *Provisioner) PendingCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pending)
}

// Running reports whether an install or repair job for the node is queued or running.
func (p *Provisioner) Running(nodeID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.running[nodeID]
	return ok
}

// PendingHostKey returns the captured host key of a node awaiting confirmation.
func (p *Provisioner) PendingHostKey(nodeID string) (HostKey, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pe, ok := p.pending[nodeID]
	if !ok {
		return HostKey{}, false
	}
	return pe.hostKey, true
}

// Close wipes every held credential and cancels running installs.
func (p *Provisioner) Close() {
	p.mu.Lock()
	p.closed = true
	for id, pe := range p.pending {
		pe.timer.Stop()
		pe.creds.wipe()
		delete(p.pending, id)
	}
	for _, cancel := range p.running {
		cancel()
	}
	p.mu.Unlock()
}

// Discard drops held credentials for the node and cancels a running install.
func (p *Provisioner) Discard(nodeID string) {
	p.mu.Lock()
	if pe, ok := p.pending[nodeID]; ok {
		pe.timer.Stop()
		pe.creds.wipe()
		delete(p.pending, nodeID)
	}
	if cancel, ok := p.running[nodeID]; ok {
		cancel()
	}
	p.mu.Unlock()
}

func fingerprintOf(k ssh.PublicKey) string { return ssh.FingerprintSHA256(k) }

func normFingerprint(fp string) string {
	fp = strings.TrimSpace(fp)
	if !strings.HasPrefix(fp, "SHA256:") {
		fp = "SHA256:" + fp
	}
	return fp
}

// Probe is ProbeHost returning only the fingerprint.
func (p *Provisioner) Probe(ctx context.Context, userID, nodeID string, t Target, creds Credentials) (string, error) {
	hk, err := p.ProbeHost(ctx, userID, nodeID, t, creds)
	return hk.Fingerprint, err
}

// ProbeHost validates the target, connects, captures the SSH host key WITHOUT
// authenticating (so no credential is ever sent to an unverified host), and
// holds the credentials in memory for CredTTL awaiting Confirm. It returns the
// host key to show the user (fingerprint, key type and the matching
// ssh-keygen command). ProbeHost owns creds from the call on: they are wiped
// on every error path.
func (p *Provisioner) ProbeHost(ctx context.Context, userID, nodeID string, t Target, creds Credentials) (HostKey, error) {
	ok := false
	defer func() {
		if !ok {
			creds.wipe()
		}
	}()
	if err := checkCreds(t, creds); err != nil {
		return HostKey{}, err
	}
	ip, err := p.policy.Validate(ctx, t.Host, t.Port)
	if err != nil {
		return HostKey{}, err
	}
	key, err := p.captureHostKey(ctx, ip, t.Port)
	if err != nil {
		return HostKey{}, err
	}
	pe := &pending{userID: userID, nodeID: nodeID, target: t, ip: ip, hostKey: hostKeyInfo(key), creds: creds}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return HostKey{}, errors.New("provision: shutting down")
	}
	if old, exists := p.pending[nodeID]; exists {
		old.timer.Stop()
		old.creds.wipe()
	}
	pe.timer = time.AfterFunc(p.cfg.CredTTL, func() { p.expire(pe) })
	p.pending[nodeID] = pe
	p.mu.Unlock()
	ok = true
	return pe.hostKey, nil
}

func checkCreds(t Target, creds Credentials) error {
	if !usernamePattern.MatchString(t.Username) {
		return fmt.Errorf("%w: invalid username", ErrBadCredentials)
	}
	if len(creds.Password) == 0 && len(creds.PrivateKey) == 0 {
		return fmt.Errorf("%w: a password or private key is required", ErrBadCredentials)
	}
	if len(creds.PrivateKey) > 0 {
		if _, err := parseSigner(creds); err != nil {
			return err
		}
	}
	if len(creds.SudoPassword) > 1024 || bytesHasNewline(creds.sudoPassword()) {
		return fmt.Errorf("%w: invalid sudo password", ErrBadCredentials)
	}
	return nil
}

func bytesHasNewline(b []byte) bool {
	for _, c := range b {
		if c == '\n' || c == '\r' {
			return true
		}
	}
	return false
}

func (p *Provisioner) expire(pe *pending) {
	p.mu.Lock()
	cur, ok := p.pending[pe.nodeID]
	if !ok || cur != pe {
		p.mu.Unlock()
		return
	}
	delete(p.pending, pe.nodeID)
	pe.creds.wipe()
	p.mu.Unlock()
	if p.hooks.SetStatus != nil {
		_ = p.hooks.SetStatus(context.Background(), pe.userID, pe.nodeID, "error")
	}
	msg := "Credentials expired before the host was confirmed. Remove this server and add it again."
	if p.hooks.Report != nil {
		p.hooks.Report(context.Background(), pe.userID, pe.nodeID, contracts.InstallReport{Failed: true, Error: CodeCredentialsExpired + ": " + msg})
	}
	p.emit(pe.userID, pe.nodeID, "", msg)
}

func (p *Provisioner) emit(userID, nodeID, phase, line string) {
	if p.hooks.Emit != nil {
		p.hooks.Emit(userID, nodeID, phase, line)
	}
}

// dialer returns a Dialer that refuses non-public addresses at connect time
// (a second line of defence behind Validate).
func (p *Provisioner) dialer() *net.Dialer {
	d := &net.Dialer{Timeout: p.cfg.DialTimeout}
	if !p.cfg.AllowPrivate {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil || net.ParseIP(host) == nil || !IPAllowed(net.ParseIP(host)) {
				return fmt.Errorf("%w: refusing to connect to %s", ErrHostDenied, host)
			}
			return nil
		}
	}
	return d
}

func (p *Provisioner) dial(ctx context.Context, ip net.IP, port int) (net.Conn, error) {
	return p.dialer().DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
}

// captureHostKey performs the SSH handshake up to key exchange and aborts in
// the host-key callback, so authentication (and thus any credential) never
// happens.
func (p *Provisioner) captureHostKey(ctx context.Context, ip net.IP, port int) (ssh.PublicKey, error) {
	nc, err := p.dial(ctx, ip, port)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, sanitizeErr(err))
	}
	defer nc.Close()
	_ = nc.SetDeadline(time.Now().Add(p.cfg.DialTimeout))
	var captured ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User: "synus-probe",
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			captured = key
			return errHostKeyCaptured
		},
		ClientVersion: "SSH-2.0-SynusHub",
		Timeout:       p.cfg.DialTimeout,
	}
	c, chans, reqs, err := ssh.NewClientConn(nc, net.JoinHostPort(ip.String(), strconv.Itoa(port)), cfg)
	if err == nil {
		// Cannot happen (the callback always errors) but never keep a session.
		go ssh.DiscardRequests(reqs)
		go func() {
			for ch := range chans {
				_ = ch.Reject(ssh.Prohibited, "")
			}
		}()
		_ = c.Close()
	}
	if captured == nil {
		return nil, fmt.Errorf("%w: SSH handshake failed: %v", ErrUnreachable, sanitizeErr(err))
	}
	return captured, nil
}

func sanitizeErr(err error) string {
	if err == nil {
		return "unknown error"
	}
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func parseSigner(c Credentials) (ssh.Signer, error) {
	var (
		s   ssh.Signer
		err error
	)
	if len(c.Passphrase) > 0 {
		s, err = ssh.ParsePrivateKeyWithPassphrase(c.PrivateKey, c.Passphrase)
	} else {
		s, err = ssh.ParsePrivateKey(c.PrivateKey)
	}
	if err != nil {
		var pm *ssh.PassphraseMissingError
		if errors.As(err, &pm) {
			return nil, fmt.Errorf("%w: the private key is encrypted; provide its passphrase", ErrBadCredentials)
		}
		// Never echo parser detail: it can quote key material.
		return nil, fmt.Errorf("%w: could not read the private key (wrong passphrase or unsupported format)", ErrBadCredentials)
	}
	return s, nil
}

// Confirm is ConfirmWithOptions with default install options.
func (p *Provisioner) Confirm(ctx context.Context, userID, nodeID, fingerprint string) error {
	return p.ConfirmWithOptions(ctx, userID, nodeID, fingerprint, contracts.InstallOpts{})
}

// ConfirmWithOptions checks the fingerprint the user confirmed against the one
// captured and, if equal, starts the install job with the given whitelisted
// options. Credentials move to the job, which wipes them when it ends.
func (p *Provisioner) ConfirmWithOptions(ctx context.Context, userID, nodeID, fingerprint string, opts contracts.InstallOpts) error {
	p.mu.Lock()
	pe, ok := p.pending[nodeID]
	if !ok {
		if _, running := p.running[nodeID]; running {
			p.mu.Unlock()
			return ErrAlreadyConfirmed // a double click: leave the running install alone
		}
	}
	if !ok || pe.userID != userID {
		p.mu.Unlock()
		return ErrNoPending
	}
	if subtle.ConstantTimeCompare([]byte(normFingerprint(fingerprint)), []byte(pe.hostKey.Fingerprint)) != 1 {
		p.mu.Unlock()
		return ErrFingerprintMismatch
	}
	script, err := p.script()
	if err != nil {
		p.mu.Unlock()
		return err
	}
	pe.opts = opts
	jctx, cancel := context.WithCancel(context.Background())
	job := &installJob{p: p, pe: pe, script: script, cancel: cancel, ctx: jctx}
	if err := p.queue.Enqueue(job); err != nil {
		p.mu.Unlock()
		cancel()
		return err
	}
	// Ownership of the credentials moves to the job.
	pe.timer.Stop()
	delete(p.pending, nodeID)
	p.running[nodeID] = cancel
	p.mu.Unlock()
	if p.hooks.SetStatus != nil {
		_ = p.hooks.SetStatus(ctx, userID, nodeID, "installing")
	}
	return nil
}

func (p *Provisioner) script() ([]byte, error) {
	if p.hooks.Script == nil {
		return nil, ErrNoScript
	}
	script, err := p.hooks.Script()
	if err != nil || len(script) == 0 {
		return nil, ErrNoScript
	}
	return script, nil
}

// Repair re-runs the installer on an existing SSH-provisioned node with fresh
// credentials, trusting only the host key fingerprint pinned when the node was
// first confirmed (no new probe, no TOFU). It is used for "Retry install" and
// "Repair". Repair owns creds from the call on and wipes them on every path.
// The host is validated again (SSRF policy) before dialling.
func (p *Provisioner) Repair(ctx context.Context, userID, nodeID string, t Target, pinnedFingerprint string, creds Credentials, ro RepairOptions) error {
	queued := false
	defer func() {
		if !queued {
			creds.wipe()
		}
	}()
	pinned := strings.TrimSpace(pinnedFingerprint)
	if pinned == "" {
		return ErrNoPinnedKey
	}
	if err := checkCreds(t, creds); err != nil {
		return err
	}
	ip, err := p.policy.Validate(ctx, t.Host, t.Port)
	if err != nil {
		return err
	}
	script, err := p.script()
	if err != nil {
		return err
	}
	pe := &pending{userID: userID, nodeID: nodeID, target: t, ip: ip,
		hostKey: HostKey{Fingerprint: normFingerprint(pinned)}, creds: creds,
		opts: ro.Install, reregister: ro.Reregister}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errors.New("provision: shutting down")
	}
	if _, running := p.running[nodeID]; running {
		p.mu.Unlock()
		return ErrInstallRunning
	}
	if old, exists := p.pending[nodeID]; exists {
		old.timer.Stop()
		old.creds.wipe()
		delete(p.pending, nodeID)
	}
	jctx, cancel := context.WithCancel(context.Background())
	job := &installJob{p: p, pe: pe, script: script, cancel: cancel, ctx: jctx, repair: true}
	if err := p.queue.Enqueue(job); err != nil {
		p.mu.Unlock()
		cancel()
		return err
	}
	queued = true
	p.running[nodeID] = cancel
	p.mu.Unlock()
	if p.hooks.SetStatus != nil {
		_ = p.hooks.SetStatus(ctx, userID, nodeID, "installing")
	}
	return nil
}

// installFlags turns the whitelisted options into fixed installer flags. No
// user-supplied text ever reaches the remote command line.
func installFlags(o contracts.InstallOpts, reregister bool) string {
	var b strings.Builder
	if o.WithDocker {
		b.WriteString(" --with-docker")
	}
	if o.WithBrowser {
		b.WriteString(" --with-browser")
	}
	if o.NoSwap {
		b.WriteString(" --no-swap")
	}
	if reregister {
		b.WriteString(" --reregister")
	}
	return b.String()
}

// shellQuote single-quotes s for POSIX sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
