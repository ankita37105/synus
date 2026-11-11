package provision

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

// Errors surfaced to the HTTP layer.
var (
	ErrNoPending           = errors.New("provision: no pending connection for this node (credentials expired?)")
	ErrAlreadyConfirmed    = errors.New("provision: this node's install was already confirmed and is running")
	ErrFingerprintMismatch = errors.New("provision: fingerprint does not match the host key shown")
	ErrNoScript            = errors.New("provision: install script unavailable")
	ErrBadCredentials      = errors.New("provision: invalid credentials")
	ErrUnreachable         = errors.New("provision: could not reach the SSH server")
)

var (
	errHostKeyCaptured = errors.New("host key captured")
	usernamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
	argSafe            = regexp.MustCompile(`^[A-Za-z0-9._~:/@+=-]{1,300}$`)
	phasePattern       = regexp.MustCompile(`\bSYNUS_PHASE[= ](connecting|installing_deps|installing_agent|starting|done)\s*$`)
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
}

// Target is where to connect.
type Target struct {
	Host     string
	Port     int
	Username string
}

// Credentials are held in memory only. Probe takes ownership of the slices and
// zeroes them when they are discarded.
type Credentials struct {
	Password   []byte
	PrivateKey []byte
	Passphrase []byte
}

func (c *Credentials) wipe() {
	for _, b := range [][]byte{c.Password, c.PrivateKey, c.Passphrase} {
		for i := range b {
			b[i] = 0
		}
	}
	c.Password, c.PrivateKey, c.Passphrase = nil, nil, nil
}

type pending struct {
	userID, nodeID string
	target         Target
	ip             net.IP
	hostKey        ssh.PublicKey
	fingerprint    string
	creds          Credentials
	timer          *time.Timer
}

// Provisioner runs the two-step (probe, confirm+install) SSH flow.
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
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 10 * time.Second
	}
	if cfg.CredTTL <= 0 {
		cfg.CredTTL = 10 * time.Minute
	}
	if cfg.WaitOnline <= 0 {
		cfg.WaitOnline = 3 * time.Minute
	}
	if cfg.PollOnlineEach <= 0 {
		cfg.PollOnlineEach = 2 * time.Second
	}
	if queue == nil {
		queue = NewGoQueue(4, 20*time.Minute)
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

// Probe validates the target, connects, captures the SSH host key WITHOUT
// authenticating (so no credential is ever sent to an unverified host), and
// holds the credentials in memory for CredTTL awaiting Confirm. It returns the
// "SHA256:..." fingerprint to show the user. Probe owns creds from the call on:
// they are wiped on every error path.
func (p *Provisioner) Probe(ctx context.Context, userID, nodeID string, t Target, creds Credentials) (string, error) {
	ok := false
	defer func() {
		if !ok {
			creds.wipe()
		}
	}()
	if !usernamePattern.MatchString(t.Username) {
		return "", fmt.Errorf("%w: invalid username", ErrBadCredentials)
	}
	if len(creds.Password) == 0 && len(creds.PrivateKey) == 0 {
		return "", fmt.Errorf("%w: a password or private key is required", ErrBadCredentials)
	}
	if len(creds.PrivateKey) > 0 {
		if _, err := parseSigner(creds); err != nil {
			return "", err
		}
	}
	ip, err := p.policy.Validate(ctx, t.Host, t.Port)
	if err != nil {
		return "", err
	}
	key, err := p.captureHostKey(ctx, ip, t.Port)
	if err != nil {
		return "", err
	}
	pe := &pending{userID: userID, nodeID: nodeID, target: t, ip: ip, hostKey: key,
		fingerprint: fingerprintOf(key), creds: creds}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", errors.New("provision: shutting down")
	}
	if old, exists := p.pending[nodeID]; exists {
		old.timer.Stop()
		old.creds.wipe()
	}
	pe.timer = time.AfterFunc(p.cfg.CredTTL, func() { p.expire(pe) })
	p.pending[nodeID] = pe
	p.mu.Unlock()
	ok = true
	return pe.fingerprint, nil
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
	p.emit(pe.userID, pe.nodeID, "", "Credentials expired before the host was confirmed. Remove this server and add it again.")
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

// Confirm checks the fingerprint the user confirmed against the one captured
// and, if equal, starts the install job. Credentials move to the job, which
// wipes them when it ends.
func (p *Provisioner) Confirm(ctx context.Context, userID, nodeID, fingerprint string) error {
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
	want := pe.fingerprint
	got := strings.TrimSpace(fingerprint)
	if !strings.HasPrefix(got, "SHA256:") {
		got = "SHA256:" + got
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		p.mu.Unlock()
		return ErrFingerprintMismatch
	}
	if p.hooks.Script == nil {
		p.mu.Unlock()
		return ErrNoScript
	}
	script, err := p.hooks.Script()
	if err != nil || len(script) == 0 {
		p.mu.Unlock()
		return ErrNoScript
	}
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

// ---- install job ----

type installJob struct {
	p      *Provisioner
	pe     *pending
	script []byte
	ctx    context.Context
	cancel context.CancelFunc
}

func (j *installJob) Name() string { return "install-node-" + j.pe.nodeID }

func (j *installJob) Run(parent context.Context) error {
	p, pe := j.p, j.pe
	// The job context ends when the queue's does or the node is discarded.
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(j.ctx, cancel)
	defer stop()

	// The redactor works on private byte copies (no immutable string of the
	// credentials is made here); they are zeroed when the job ends.
	red := &Redactor{}
	red.AddBytes(pe.creds.Password)
	red.AddBytes(pe.creds.Passphrase)
	red.AddBytes(pe.creds.PrivateKey)
	defer func() {
		red.Wipe()
		pe.creds.wipe()
		p.mu.Lock()
		delete(p.running, pe.nodeID)
		p.mu.Unlock()
		j.cancel()
	}()
	fail := func(msg string, err error) error {
		if p.hooks.SetStatus != nil {
			_ = p.hooks.SetStatus(context.Background(), pe.userID, pe.nodeID, "error")
		}
		line := msg
		if err != nil {
			line += ": " + sanitizeErr(err)
		}
		p.emit(pe.userID, pe.nodeID, "", red.Line(line))
		return errors.New(red.Line(line))
	}

	p.emit(pe.userID, pe.nodeID, "connecting", "Connecting to "+pe.target.Host+" (host key "+pe.fingerprint+")")
	client, err := p.dialPinned(ctx, pe)
	if err != nil {
		return fail("Could not log in to the server", err)
	}
	defer client.Close()

	// Is the login user root?
	var uid bytes.Buffer
	if _, err := runCmd(ctx, client, "id -u", nil, func(l string) { uid.WriteString(l) }); err != nil {
		return fail("Could not run commands on the server", err)
	}
	isRoot := strings.TrimSpace(uid.String()) == "0"

	token, err := p.hooks.IssueJoinToken(ctx, pe.userID, pe.nodeID)
	if err != nil {
		return fail("Could not create a join token", err)
	}
	red.Add(token)
	hub := p.cfg.PublicURL
	if !argSafe.MatchString(token) || !argSafe.MatchString(hub) {
		return fail("Refusing to run: unsafe installer arguments", nil)
	}
	// The join token never appears in any remote argv (not even briefly in the
	// login shell's `-c` or in `env`): it is the first line of the stdin stream
	// (after the sudo password line, if any), exported by the very bash that then
	// runs the script. That bash is started by sudo when needed, so sudo needs no
	// --preserve-env either.
	tokenLine := []byte("export SYNUS_JOIN_TOKEN=" + shellQuote(token) + "\n")
	payload := func() []byte { return append(append([]byte{}, tokenLine...), j.script...) }
	tail := " bash -s -- --hub " + shellQuote(hub)

	var (
		cmd   string
		stdin io.Reader
	)
	switch {
	case isRoot:
		cmd, stdin = "exec"+tail, bytes.NewReader(payload())
	default:
		// Non-root: prefer passwordless sudo; else feed the password to
		// `sudo -S` on stdin (never argv), followed by the script.
		code, err := runCmd(ctx, client, "sudo -n true", nil, func(string) {})
		if err != nil && code < 0 {
			return fail("Could not run commands on the server", err)
		}
		switch {
		case code == 0:
			cmd, stdin = "exec sudo -n"+tail, bytes.NewReader(payload())
		case len(pe.creds.Password) > 0:
			pw := append(append([]byte{}, pe.creds.Password...), '\n')
			defer func() {
				for i := range pw {
					pw[i] = 0
				}
			}()
			cmd = "exec sudo -S -p '' -k" + tail
			stdin = io.MultiReader(bytes.NewReader(pw), bytes.NewReader(payload()))
		default:
			return fail("This user needs a password for sudo. Connect as root, use a user with passwordless sudo, or use the manual install command", nil)
		}
	}

	p.emit(pe.userID, pe.nodeID, "installing_deps", "Running the installer")
	code, err := runCmd(ctx, client, cmd, stdin, func(line string) {
		if m := phasePattern.FindStringSubmatch(line); m != nil {
			p.emit(pe.userID, pe.nodeID, m[1], "")
			return
		}
		// Installer output is NOT forwarded: only phase markers and the exit
		// status reach the user, so nothing the remote host prints can leak.
	})
	if err != nil && code < 0 {
		return fail("The install session failed", err)
	}
	if code != 0 {
		return fail("The installer exited with an error (code "+strconv.Itoa(code)+")", nil)
	}

	// Credentials are no longer needed once the installer is done.
	pe.creds.wipe()
	_ = client.Close()

	p.emit(pe.userID, pe.nodeID, "starting", "Installer finished; waiting for the agent to connect")
	if p.hooks.NodeOnline == nil {
		return nil
	}
	deadline := time.NewTimer(p.cfg.WaitOnline)
	defer deadline.Stop()
	tick := time.NewTicker(p.cfg.PollOnlineEach)
	defer tick.Stop()
	for {
		if p.hooks.NodeOnline(ctx, pe.userID, pe.nodeID) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fail("Install was cancelled", nil)
		case <-deadline.C:
			return fail("The agent was installed but did not connect to the hub in time", nil)
		case <-tick.C:
		}
	}
}

// dialPinned connects to the IP validated at probe time and verifies the host
// key against the pinned one before any credential is sent.
func (p *Provisioner) dialPinned(ctx context.Context, pe *pending) (*ssh.Client, error) {
	var auth []ssh.AuthMethod
	if len(pe.creds.PrivateKey) > 0 {
		signer, err := parseSigner(pe.creds)
		if err != nil {
			return nil, err
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if len(pe.creds.Password) > 0 {
		// The ssh API needs strings; make them only at the moment of use (during
		// the handshake) instead of holding one for the whole job. The slice is
		// the credentials' own, so it is zeroed with them.
		pwb := pe.creds.Password
		auth = append(auth, ssh.PasswordCallback(func() (string, error) { return string(pwb), nil }),
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				ans := make([]string, len(qs))
				for i := range ans {
					ans[i] = string(pwb)
				}
				return ans, nil
			}))
	}
	addr := net.JoinHostPort(pe.ip.String(), strconv.Itoa(pe.target.Port))
	nc, err := p.dial(ctx, pe.ip, pe.target.Port)
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(30 * time.Second))
	cfg := &ssh.ClientConfig{
		User:            pe.target.Username,
		Auth:            auth,
		HostKeyCallback: ssh.FixedHostKey(pe.hostKey),
		ClientVersion:   "SSH-2.0-SynusHub",
		Timeout:         p.cfg.DialTimeout,
	}
	c, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		return nil, err
	}
	_ = nc.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

// shellQuote single-quotes s for POSIX sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runCmd executes cmd in a fresh session, feeding stdin and calling onLine for
// every line of stdout+stderr. It returns the exit status (-1 when it could not
// be determined).
func runCmd(ctx context.Context, c *ssh.Client, cmd string, stdin io.Reader, onLine func(string)) (int, error) {
	sess, err := c.NewSession()
	if err != nil {
		return -1, err
	}
	defer sess.Close()
	if stdin != nil {
		sess.Stdin = stdin
	}
	so, err := sess.StdoutPipe()
	if err != nil {
		return -1, err
	}
	se, err := sess.StderrPipe()
	if err != nil {
		return -1, err
	}
	if err := sess.Start(cmd); err != nil {
		return -1, err
	}
	var (
		lmu sync.Mutex
		wg  sync.WaitGroup
	)
	pump := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			lmu.Lock()
			onLine(sc.Text())
			lmu.Unlock()
		}
		_, _ = io.Copy(io.Discard, r)
	}
	wg.Add(2)
	go pump(so)
	go pump(se)

	done := make(chan error, 1)
	go func() {
		wg.Wait()
		done <- sess.Wait()
	}()
	select {
	case err := <-done:
		if err == nil {
			return 0, nil
		}
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			return ee.ExitStatus(), nil
		}
		return -1, err
	case <-ctx.Done():
		_ = sess.Close()
		_ = c.Close()
		return -1, ctx.Err()
	}
}
