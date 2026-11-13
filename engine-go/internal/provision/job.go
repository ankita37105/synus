package provision

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/synus/hub/internal/contracts"
)

// Machine-readable failure codes (the part before ": " in
// contracts.InstallReport.Error). Installer-side codes come from its
// `SYNUS_ERROR <code> <message>` lines and are passed through as-is.
const (
	CodeUnreachable        = "ssh_unreachable"
	CodeAuthFailed         = "ssh_auth_failed"
	CodeMFAUnsupported     = "ssh_mfa_unsupported"
	CodeHostKeyChanged     = "host_key_changed"
	CodeBadCredentials     = "invalid_credentials"
	CodeSessionFailed      = "ssh_session_failed"
	CodeSudoRequired       = "sudo_password_required"
	CodeSudoRejected       = "sudo_password_rejected"
	CodeJoinToken          = "join_token_failed"
	CodeUnsafeArgs         = "unsafe_arguments"
	CodeInstallTimeout     = "install_timeout"
	CodeInstallerFailed    = "installer_failed"
	CodeCancelled          = "cancelled"
	CodeLinkNotConnected   = "link_not_connected"
	CodeAgentMissing       = "agent_missing"
	CodeCredentialsExpired = "credentials_expired"
)

// InstallError is what a failed install job returns.
type InstallError struct {
	Code    string
	Message string // redacted, user-facing
}

func (e *InstallError) Error() string { return e.Code + ": " + e.Message }

// tailLines is how many redacted output lines a failure report keeps.
const tailLines = 200

// exitAgentMissing is install.sh's exit status for "link connected, agent
// missing or unhealthy" (the link can retry the agent install).
const exitAgentMissing = 3

var (
	phasePattern    = regexp.MustCompile(`\bSYNUS_PHASE[= ](connecting|installing_deps|installing_agent|starting|done)\s*$`)
	synusErrPattern = regexp.MustCompile(`\bSYNUS_ERROR\s+([a-z][a-z0-9_]{0,47})\s*(.*)$`)
	// forwardPattern selects installer lines shown live to the user: errors,
	// warnings and heartbeats of long steps. Everything else only goes to the tail.
	forwardPattern = regexp.MustCompile(`^\[synus-install\] (ERROR: |WARNING: |still working: )`)
	uidPattern     = regexp.MustCompile(`^SYNUS_UID=(\d+)\s*$`)
)

// Remote commands. None contains user-supplied text.
const (
	// uidCmd prints the uid behind a marker so shell-rc or MOTD noise on stdout
	// cannot be mistaken for it.
	uidCmd        = `printf 'SYNUS_UID=%s\n' "$(id -u)"`
	sudoCheckCmd  = "sudo -n true"
	sudoVerifyCmd = "sudo -S -p '' -k -v"
	diagScript    = "systemctl is-active synus-link synus-agent 2>&1; journalctl -u synus-link -n 40 --no-pager -o cat 2>&1"
)

// ring keeps the last n lines.
type ring struct {
	lines []string
	next  int
	full  bool
}

func newRing(n int) *ring { return &ring{lines: make([]string, n)} }

func (r *ring) add(s string) {
	r.lines[r.next] = s
	r.next = (r.next + 1) % len(r.lines)
	if r.next == 0 {
		r.full = true
	}
}

func (r *ring) String() string {
	var out []string
	if r.full {
		out = append(out, r.lines[r.next:]...)
	}
	out = append(out, r.lines[:r.next]...)
	s := strings.Join(out, "\n")
	if len(s) > contracts.MaxInstallLogTail {
		s = s[len(s)-contracts.MaxInstallLogTail:]
	}
	return s
}

// privilege is how the job reaches root.
type privilege struct {
	prefix string // "" (root), "sudo -n " or "sudo -S -p '' -k "
	pw     []byte // the sudo password line (with '\n') for sudo -S; zeroed by wipe
}

func (pv *privilege) stdin(rest []byte) io.Reader {
	if len(pv.pw) == 0 {
		return bytes.NewReader(rest)
	}
	return io.MultiReader(bytes.NewReader(append([]byte(nil), pv.pw...)), bytes.NewReader(rest))
}

func (pv *privilege) wipe() {
	for i := range pv.pw {
		pv.pw[i] = 0
	}
	pv.pw = nil
}

// ---- install job ----

type installJob struct {
	p      *Provisioner
	pe     *pending
	script []byte
	ctx    context.Context
	cancel context.CancelFunc
	repair bool

	red      *Redactor
	tail     *ring
	phase    string
	instCode string // last SYNUS_ERROR code from the installer
	instMsg  string
	lastFwd  string
}

func (j *installJob) Name() string { return "install-node-" + j.pe.nodeID }

func (j *installJob) emit(phase, line string) {
	if phase != "" {
		j.phase = phase
	}
	j.p.emit(j.pe.userID, j.pe.nodeID, phase, line)
}

// onInstallerLine handles one line of installer output: phases become phase
// events, error/warning/heartbeat lines are forwarded (redacted), and every
// line goes to the redacted tail kept for the failure report.
func (j *installJob) onInstallerLine(raw string) {
	line := j.red.Line(raw)
	j.tail.add(line)
	if m := phasePattern.FindStringSubmatch(raw); m != nil {
		j.emit(m[1], "")
		return
	}
	if m := synusErrPattern.FindStringSubmatch(line); m != nil {
		j.instCode, j.instMsg = m[1], strings.TrimSpace(m[2])
		// install.sh prints "ERROR: <msg>" right before; forward only if not.
		if j.lastFwd != "ERROR: "+j.instMsg {
			j.emit("", "ERROR: "+j.instMsg)
		}
		return
	}
	if forwardPattern.MatchString(line) {
		fwd := strings.TrimPrefix(line, "[synus-install] ")
		j.lastFwd = fwd
		j.emit("", fwd)
	}
}

func (j *installJob) Run(parent context.Context) error {
	p, pe := j.p, j.pe
	// The job context ends when the queue's does or the node is discarded.
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(j.ctx, cancel)
	defer stop()

	// The redactor works on private byte copies (no immutable string of the
	// credentials is made here); they are zeroed when the job ends.
	j.red = &Redactor{}
	j.red.AddBytes(pe.creds.Password)
	j.red.AddBytes(pe.creds.Passphrase)
	j.red.AddBytes(pe.creds.PrivateKey)
	j.red.AddBytes(pe.creds.SudoPassword)
	j.tail = newRing(tailLines)
	pv := &privilege{}
	defer func() {
		pv.wipe()
		j.red.Wipe()
		pe.creds.wipe()
		p.mu.Lock()
		delete(p.running, pe.nodeID)
		p.mu.Unlock()
		j.cancel()
	}()
	fail := func(code, msg string, err error) error {
		if err != nil {
			msg += ": " + sanitizeErr(err)
		}
		msg = j.red.Line(msg)
		j.tail.add("[synus-hub] " + msg)
		if p.hooks.SetStatus != nil {
			_ = p.hooks.SetStatus(context.Background(), pe.userID, pe.nodeID, "error")
		}
		if p.hooks.Report != nil {
			p.hooks.Report(context.Background(), pe.userID, pe.nodeID, contracts.InstallReport{
				Phase: j.phase, Failed: true, Error: code + ": " + msg, LogTail: j.tail.String()})
		}
		j.emit("", msg)
		return &InstallError{Code: code, Message: msg}
	}

	what := "Connecting to "
	if j.repair {
		what = "Reconnecting to "
	}
	j.emit("connecting", what+pe.target.Host+" (host key "+pe.hostKey.Fingerprint+")")
	client, err := p.dialPinned(ctx, pe)
	if err != nil {
		var le *loginError
		if errors.As(err, &le) {
			return fail(le.code, le.msg, le.err)
		}
		return fail(CodeUnreachable, "Could not log in to the server", err)
	}
	defer client.Close()
	kaStop := make(chan struct{})
	defer close(kaStop)
	go keepAlive(client, p.cfg.KeepAlive, kaStop)

	// Is the login user root? (parsed from a marker line, see uidCmd)
	uid := ""
	if _, err := runCmd(ctx, client, uidCmd, nil, func(l string) {
		if m := uidPattern.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			uid = m[1]
		}
	}); err != nil {
		return fail(CodeSessionFailed, "Could not run commands on the server", err)
	}
	if uid == "" {
		return fail(CodeSessionFailed, "Could not run commands on the server (no answer to a test command; is the login shell restricted?)", nil)
	}

	if uid != "0" {
		// Non-root: prefer passwordless sudo; else check the sudo password in a
		// session of its own first, so a wrong password can never make sudo read
		// further stdin lines (the join token, the script) as password attempts.
		code, err := runCmd(ctx, client, sudoCheckCmd, nil, func(string) {})
		if err != nil && code < 0 {
			return fail(CodeSessionFailed, "Could not run commands on the server", err)
		}
		switch sp := pe.creds.sudoPassword(); {
		case code == 0:
			pv.prefix = "sudo -n "
		case len(sp) > 0:
			pv.pw = append(append([]byte(nil), sp...), '\n')
			code, err := runCmd(ctx, client, sudoVerifyCmd, pv.stdin(nil), func(string) {})
			if err != nil && code < 0 {
				return fail(CodeSessionFailed, "Could not run commands on the server", err)
			}
			if code != 0 {
				return fail(CodeSudoRejected, "sudo did not accept the password for "+pe.target.Username+
					" (or the user may not use sudo). Check the sudo password, or connect as root", nil)
			}
			pv.prefix = "sudo -S -p '' -k "
		default:
			return fail(CodeSudoRequired, "This user needs a password for sudo. Enter the sudo password, connect as root, use a user with passwordless sudo, or use the manual install command", nil)
		}
	}

	token, err := p.hooks.IssueJoinToken(ctx, pe.userID, pe.nodeID)
	if err != nil {
		return fail(CodeJoinToken, "Could not create a join token", err)
	}
	j.red.Add(token)
	hub := p.cfg.PublicURL
	if !argSafe.MatchString(token) || !argSafe.MatchString(hub) {
		return fail(CodeUnsafeArgs, "Refusing to run: unsafe installer arguments", nil)
	}
	// The join token never appears in any remote argv (not even briefly in the
	// login shell's `-c` or in `env`): it is the first line of the stdin stream
	// (after the sudo password line, if any), exported by the very bash that then
	// runs the script. That bash is started by sudo when needed, so sudo needs no
	// --preserve-env either.
	payload := append([]byte("export SYNUS_JOIN_TOKEN="+shellQuote(token)+"\n"), j.script...)
	cmd := "exec " + pv.prefix + "bash -s -- --hub " + shellQuote(hub) + installFlags(pe.opts, pe.reregister)

	j.emit("installing_deps", "Running the installer")
	ictx, icancel := context.WithTimeout(ctx, p.cfg.InstallTimeout)
	code, err := runCmd(ictx, client, cmd, pv.stdin(payload), j.onInstallerLine)
	ictxErr := ictx.Err()
	icancel()
	for i := range payload {
		payload[i] = 0
	}
	if err != nil && code < 0 {
		switch {
		case j.ctx.Err() != nil:
			return fail(CodeCancelled, "Install was cancelled", nil)
		case errors.Is(ictxErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			return fail(CodeInstallTimeout, "The installer did not finish in "+p.cfg.InstallTimeout.String(), nil)
		}
		return fail(CodeSessionFailed, "The install session failed (connection lost?)", err)
	}
	agentMissing := false
	switch code {
	case 0:
	case exitAgentMissing:
		agentMissing = true
		j.emit("", "The link is installed but the agent did not start; you can retry the agent install from the server page")
	default:
		if j.instCode != "" {
			return fail(j.instCode, j.instMsg, nil)
		}
		return fail(CodeInstallerFailed, "The installer exited with an error (code "+strconv.Itoa(code)+")", nil)
	}

	j.emit("starting", "Installer finished; waiting for the agent to connect")
	if p.hooks.NodeOnline == nil {
		pe.creds.wipe()
		return nil
	}
	// The connection (and the sudo password, for diagnostics) is kept until the
	// node is online: on a timeout the hub looks at the link service first.
	deadline := time.NewTimer(p.cfg.WaitOnline)
	defer deadline.Stop()
	tick := time.NewTicker(p.cfg.PollOnlineEach)
	defer tick.Stop()
	for {
		if p.hooks.NodeOnline(ctx, pe.userID, pe.nodeID) {
			break
		}
		select {
		case <-ctx.Done():
			return fail(CodeCancelled, "Install was cancelled", nil)
		case <-deadline.C:
			j.diagnose(ctx, client, pv)
			return fail(CodeLinkNotConnected, "The installer finished but the server did not connect to the hub in time", nil)
		case <-tick.C:
		}
	}
	pe.creds.wipe()
	pv.wipe()
	_ = client.Close()
	if agentMissing && p.hooks.Report != nil {
		msg := "the link is connected but the agent is not running"
		if j.instCode == CodeAgentMissing || strings.HasPrefix(j.instCode, "agent_") {
			msg = j.instMsg
		}
		p.hooks.Report(context.Background(), pe.userID, pe.nodeID, contracts.InstallReport{
			Phase: j.phase, Error: CodeAgentMissing + ": " + msg, LogTail: j.tail.String()})
	}
	return nil
}

// diagnose runs `systemctl is-active` and a journal tail for the link service
// (as root, through the same privilege the install used) and forwards the
// redacted lines, so a node that never came online explains itself.
func (j *installJob) diagnose(ctx context.Context, client *ssh.Client, pv *privilege) {
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	j.emit("", "Checking the link service on the server")
	n := 0
	_, _ = runCmd(dctx, client, pv.prefix+"sh -c "+shellQuote(diagScript), pv.stdin(nil), func(raw string) {
		line := j.red.Line(raw)
		j.tail.add(line)
		if n < 40 {
			n++
			j.emit("", line)
		}
	})
}
