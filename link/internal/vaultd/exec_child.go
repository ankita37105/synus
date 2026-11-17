package vaultd

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Launching an approved command (PVAULT-NODE 3.3). vaultd must not start the command itself: a child of
// synus-vaultd.service inherits its sandbox (no /home, read-only system, no W+X memory) and vaultd would need
// CAP_SETUID. Instead systemd socket activation starts `synus-vaultd exec-child` as the agent user
// (synus-vault-exec@.service) for every connection to /run/synus/vault-exec.sock. That socket is root:synus-vault
// 0660, so only vaultd (and root) can connect; the agent uid cannot.
//
// Wire format. Request: one frame {u32 length, JSON ExecRequest}. Reply: frames {u8 kind, u32 length, payload}
// with kind 'o' (stdout bytes), 'e' (stderr bytes) and finally 'x' (JSON ExecExit).

// DefaultExecSocket is the socket the exec-child units listen on.
const DefaultExecSocket = "/run/synus/vault-exec.sock"

const (
	maxExecReq     = 1 << 20
	maxExecChunk   = 32 << 10
	maxExecArgs    = 128
	maxExecEnv     = 256
	maxExecRuntime = 5 * time.Minute
	frameStdout    = 'o'
	frameStderr    = 'e'
	frameExit      = 'x'
)

// ExecRequest is what vaultd sends to an exec-child: everything the child needs and the hashes it must still
// find on disk right before exec.
type ExecRequest struct {
	Exe      string       `json:"exe"`
	Argv     []string     `json:"argv"`
	Cwd      string       `json:"cwd"`
	Env      []string     `json:"env"` // KEY=VALUE, already filtered by vaultd; holds the secrets
	ExeSHA   string       `json:"exe_sha256"`
	Scripts  []ScriptBind `json:"scripts,omitempty"`
	TimeoutS int          `json:"timeout_s,omitempty"`
}

// ExecExit is the final frame.
type ExecExit struct {
	Code  int    `json:"code"`
	Error string `json:"error,omitempty"`
}

// envDenied lists names that change which code a program loads. vaultd never sends them (its allowlist) and the
// child refuses them anyway.
func envDenied(name string) bool {
	u := strings.ToUpper(name)
	for _, p := range []string{"LD_", "PYTHON", "PERL", "RUBY", "NODE_", "BASH_", "DYLD_", "JAVA_TOOL", "_JAVA", "GCONV", "LOCPATH", "NLSPATH"} {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	switch u {
	case "ENV", "IFS", "PS4", "SHELLOPTS", "BASHOPTS", "CDPATH", "GLOBIGNORE", "PROMPT_COMMAND", "HOSTALIASES", "TERMINFO", "TERMCAP":
		return true
	}
	return false
}

// ValidateExecRequest is the child's gate: it refuses anything that is not an absolute, existing, hashed command.
// It runs before anything is started and never looks at the secret values.
func ValidateExecRequest(r *ExecRequest) error {
	if r == nil {
		return errors.New("empty request")
	}
	if !filepath.IsAbs(r.Exe) || filepath.Clean(r.Exe) != r.Exe {
		return errors.New("exe must be a clean absolute path")
	}
	if !filepath.IsAbs(r.Cwd) || filepath.Clean(r.Cwd) != r.Cwd {
		return errors.New("cwd must be a clean absolute path")
	}
	if len(r.Argv) == 0 || len(r.Argv) > maxExecArgs {
		return errors.New("argv must have 1 to 128 words")
	}
	for _, a := range r.Argv {
		if len(a) > 8192 || strings.ContainsRune(a, 0) {
			return errors.New("bad argv word")
		}
	}
	if len(r.Env) > maxExecEnv {
		return errors.New("too many environment variables")
	}
	for _, kv := range r.Env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 || len(kv) > 64<<10 || strings.ContainsRune(kv, 0) {
			return errors.New("bad environment entry")
		}
		k := kv[:i]
		for j := 0; j < len(k); j++ {
			c := k[j]
			if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || j > 0 && c >= '0' && c <= '9') {
				return errors.New("bad environment name")
			}
		}
		if envDenied(k) {
			return errors.New("environment variable " + k + " is not allowed")
		}
	}
	if !hex64Re.MatchString(strings.ToLower(r.ExeSHA)) {
		return errors.New("exe_sha256 is required")
	}
	if len(r.Scripts) > maxBindFiles {
		return errors.New("too many script hashes")
	}
	for _, s := range r.Scripts {
		if !filepath.IsAbs(s.Path) || (s.SHA != OpaqueSHA && !hex64Re.MatchString(strings.ToLower(s.SHA))) {
			return errors.New("bad script hash")
		}
	}
	return nil
}

// recheck hashes the executable and every script again, right before exec, and refuses on any difference.
func (r *ExecRequest) recheck() error {
	if fi, err := os.Stat(r.Cwd); err != nil || !fi.IsDir() {
		return errors.New("cwd is not a directory")
	}
	got, err := hashFile(r.Exe, -1)
	if err != nil {
		return errors.New("cannot read the executable")
	}
	if got != strings.ToLower(r.ExeSHA) {
		return errors.New("the executable changed after the user approved")
	}
	for _, s := range r.Scripts {
		if s.SHA == OpaqueSHA {
			continue // vaultd could not read it either; the user was told this approval is once-only
		}
		h, err := hashFile(s.Path, maxBindFileBytes)
		if err != nil || h != strings.ToLower(s.SHA) {
			return errors.New("a script changed after the user approved")
		}
	}
	return nil
}

type frameOut struct {
	mu sync.Mutex
	w  io.Writer
}

func (f *frameOut) put(kind byte, p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var hdr [5]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(p)))
	if _, err := f.w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := f.w.Write(p)
	return err
}

type kindWriter struct {
	f    *frameOut
	kind byte
}

func (k kindWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		c := p
		if len(c) > maxExecChunk {
			c = c[:maxExecChunk]
		}
		if err := k.f.put(k.kind, c); err != nil {
			return n - len(p), err
		}
		p = p[len(c):]
	}
	return n, nil
}

// ServeExecChild reads one request from in, runs the command, writes frames to out. It is the body of
// `synus-vaultd exec-child` (in = out = the activated socket). It refuses to run as root.
func ServeExecChild(ctx context.Context, in io.Reader, out io.Writer) error {
	fo := &frameOut{w: out}
	fail := func(msg string) error {
		_ = fo.put(frameExit, mustJSON(ExecExit{Code: 126, Error: msg}))
		return errors.New(msg)
	}
	if os.Geteuid() == 0 {
		return fail("exec-child must not run as root")
	}
	var hdr [4]byte
	if _, err := io.ReadFull(in, hdr[:]); err != nil {
		return fail("no request")
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > maxExecReq {
		return fail("request size")
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(in, body); err != nil {
		return fail("short request")
	}
	var req ExecRequest
	err := json.Unmarshal(body, &req)
	zero(body)
	if err != nil {
		return fail("request is not valid JSON")
	}
	defer func() {
		for i := range req.Env {
			req.Env[i] = ""
		}
	}()
	if err := ValidateExecRequest(&req); err != nil {
		return fail(err.Error())
	}
	if err := req.recheck(); err != nil {
		return fail(err.Error())
	}
	to := time.Duration(req.TimeoutS) * time.Second
	if to <= 0 || to > maxExecRuntime {
		to = maxExecRuntime
	}
	rctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	cmd := exec.CommandContext(rctx, req.Exe, req.Argv[1:]...)
	cmd.Args = append([]string{req.Argv[0]}, req.Argv[1:]...)
	cmd.Dir = req.Cwd
	cmd.Env = req.Env
	cmd.Stdout, cmd.Stderr = kindWriter{fo, frameStdout}, kindWriter{fo, frameStderr}
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()
	ex := ExecExit{}
	if runErr != nil {
		var ee *exec.ExitError
		switch {
		case errors.As(runErr, &ee):
			ex.Code = ee.ExitCode()
			if ex.Code < 0 {
				ex.Code = 137
			}
		case rctx.Err() != nil:
			ex.Code, ex.Error = 124, "the command timed out"
		default:
			ex.Code, ex.Error = 127, "the command could not be started"
		}
	}
	return fo.put(frameExit, mustJSON(ex))
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// runExecChild is `synus-vaultd exec-child`: stdin and stdout are the activated socket.
func runExecChild(stderr io.Writer) int {
	if err := execChildPeerCheck(os.Stdin); err != nil {
		fmt.Fprintln(stderr, "exec-child:", err)
		return 1
	}
	if err := ServeExecChild(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(stderr, "exec-child:", err)
		return 1
	}
	return 0
}

// InProcessExecDial connects to a ServeExecChild running in this process over a pipe. Tests only: production
// vaultd dials the activated socket.
func InProcessExecDial(ctx context.Context) (net.Conn, error) {
	c1, c2 := net.Pipe()
	go func() {
		_ = ServeExecChild(context.Background(), c2, c2)
		_ = c2.Close()
	}()
	return c1, nil
}

// runViaChild sends req on conn and collects the framed output.
func runViaChild(conn net.Conn, req *ExecRequest, so, se io.Writer) (ExecExit, error) {
	b, err := json.Marshal(req)
	if err != nil || len(b) > maxExecReq {
		return ExecExit{}, errors.New("request too large")
	}
	buf := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(buf, uint32(len(b)))
	copy(buf[4:], b)
	zero(b)
	_, err = conn.Write(buf)
	zero(buf)
	if err != nil {
		return ExecExit{}, errors.New("the exec service closed the connection")
	}
	for {
		var h [5]byte
		if _, err := io.ReadFull(conn, h[:]); err != nil {
			return ExecExit{}, errors.New("the exec service closed the connection")
		}
		n := binary.BigEndian.Uint32(h[1:])
		if n > maxExecChunk {
			return ExecExit{}, errors.New("the exec service sent a bad frame")
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(conn, p); err != nil {
			return ExecExit{}, errors.New("the exec service closed the connection")
		}
		switch h[0] {
		case frameStdout:
			_, _ = so.Write(p)
		case frameStderr:
			_, _ = se.Write(p)
		case frameExit:
			var x ExecExit
			if json.Unmarshal(p, &x) != nil {
				return ExecExit{}, errors.New("the exec service sent a bad exit frame")
			}
			return x, nil
		default:
			return ExecExit{}, errors.New("the exec service sent a bad frame")
		}
	}
}
