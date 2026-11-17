package vaultd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os/user"
	"strings"
	"sync"
	"time"
)

const (
	execOutCap         = 2 << 20 // per stream, before redaction
	defaultExecTimeout = 5 * time.Minute
)

// execEnvAllow is every variable the agent may pass through to an approved child. Anything that changes what
// code a program loads (LD_*, PYTHON*, NODE_OPTIONS, BASH_ENV, ...) is not in it.
var execEnvAllow = map[string]bool{"HOME": true, "LANG": true, "TERM": true, "TZ": true, "USER": true,
	"LOGNAME": true, "TMPDIR": true, "SHELL": true, "LANGUAGE": true}

// opExecRun runs ONE approved command as the agent uid with the secrets in its environment and returns the
// redacted output and the exit code. Values never go back to the caller: the agent never receives them, only the
// output of the command the user approved (PVAULT-NODE 3.3).
func opExecRun(ctx context.Context, d *Daemon, p Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Labels []string          `json:"labels"`
		Token  string            `json:"approval_token"`
		Argv   []string          `json:"argv"`
		Cwd    string            `json:"cwd"`
		Env    map[string]string `json:"env"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if p.UID != d.Cfg.AgentUID || p.UID == 0 {
		return nil, errf("unauthorized_peer", "exec_run is only for the synus-secrets CLI")
	}
	if len(a.Labels) == 0 || len(a.Labels) > 16 {
		return nil, errf("bad_request", "labels, argv and cwd are required")
	}
	if err := checkArgv(a.Argv); err != nil {
		return nil, err
	}
	aud.label = strings.Join(a.Labels, ",")
	bind, err := InspectExec(a.Argv, a.Cwd, d.Cfg.AgentUID)
	if err != nil {
		return nil, err
	}
	if a.Token == "" {
		return nil, errf("approval_required", "the user must approve this command first")
	}
	if err := d.consumeApproval(a.Token, a.Labels, ArgvSHA256(a.Argv), bind.Digest); err != nil {
		return nil, err
	}
	env, refs, err := d.collectEnv(a.Labels)
	if err != nil {
		return nil, err
	}
	defer func() {
		for k := range env {
			env[k] = ""
		}
	}()

	to := d.ExecTimeout
	if to <= 0 {
		to = defaultExecTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, to+15*time.Second)
	defer cancel()
	home := ""
	if u, err := user.LookupId(itoa(d.Cfg.AgentUID)); err == nil {
		home = u.HomeDir
	}
	cenv := []string{"PATH=" + ExecPATH}
	if home != "" {
		cenv = append(cenv, "HOME="+home)
	}
	for k, v := range a.Env {
		if execEnvAllow[k] && !(k == "HOME" && home != "") && len(v) <= 4096 && !strings.ContainsRune(v, 0) {
			cenv = append(cenv, k+"="+v)
		}
	}
	for k, v := range env {
		cenv = append(cenv, k+"="+v)
	}
	req := &ExecRequest{Exe: bind.ExePath, Argv: a.Argv, Cwd: bind.Cwd, Env: cenv, ExeSHA: bind.ExeSHA,
		Scripts: bind.Scripts, TimeoutS: int(to / time.Second)}
	var so, se capBuf
	exit, runErr := d.runApproved(rctx, req, &so, &se)
	for i := range cenv {
		cenv[i] = ""
	}
	if runErr != nil {
		return nil, errf("exec_unavailable", "vaultd cannot start the command: %v", runErr)
	}

	if exit.Code == 126 && exit.Error != "" {
		return nil, errf("approval_invalid", "%s", exit.Error) // the child's last check before exec failed
	}
	red := NewRedactor()
	for k, v := range env {
		m := refs[k]
		if m == "" {
			m = k
		}
		red.Add(m, v)
	}
	code, errText := exit.Code, exit.Error
	out, _ := red.Redact(so.String())
	er, _ := red.Redact(se.String())
	if errText != "" {
		er += errText + "\n"
	}
	return map[string]any{"exit_code": code, "stdout": out, "stderr": er, "truncated": so.over || se.over}, nil
}

// capBuf keeps the first execOutCap bytes and drops the rest.
type capBuf struct {
	mu   sync.Mutex
	b    bytes.Buffer
	over bool
}

func (c *capBuf) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := execOutCap - c.b.Len(); room < len(p) {
		c.over = true
		if room > 0 {
			c.b.Write(p[:room])
		}
		return len(p), nil
	}
	return c.b.Write(p)
}

func (c *capBuf) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.b.String()
}

// runApproved hands req to an exec-child and relays its output frames.
func (d *Daemon) runApproved(ctx context.Context, req *ExecRequest, so, se io.Writer) (ExecExit, error) {
	dial := d.ExecDial
	if dial == nil {
		path := d.Cfg.ExecSocket
		dial = func(ctx context.Context) (net.Conn, error) {
			var nd net.Dialer
			dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return nd.DialContext(dctx, "unix", path)
		}
	}
	conn, err := dial(ctx)
	if err != nil {
		return ExecExit{}, errors.New("the exec service is not reachable (is synus-vault-exec.socket enabled?)")
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return runViaChild(conn, req, so, se)
}
