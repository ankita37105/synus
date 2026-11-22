// Package delegate implements the local delegation channel between the agent and
// synus-link: a unix socket speaking one JSON request and one JSON response per
// connection, plus the `synus-delegate` CLI that talks to it.
//
// The socket is the only way the agent can hand a sub-task to another server. It never
// carries secrets: only a goal, a target and a project slug go in, only a child task id,
// a status and a summary come out.
package delegate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Operations.
const (
	OpDelegate = "delegate"
	OpWait     = "wait"
	// OpOutbox asks for the task's outbox directory; OpSendFile uploads what is in it.
	OpOutbox   = "outbox"
	OpSendFile = "send_file"
	// OpPrivileged runs one allowlisted root operation through the broker after the user approves it in chat.
	OpPrivileged = "privileged"
	// OpSecretRun asks the user (an approval card) to run ONE exact command with the labelled vault secrets in its
	// environment; the answer carries a single-use token for vaultd exec_env. Used by `synus-secrets run`.
	OpSecretRun = "secret_run"
)

// Limits.
const (
	MaxRequestBytes = 2 << 20 // room for a 1 MiB privileged file.write payload (base64)
	MaxGoalBytes    = 16 << 10
	// MaxWait caps one wait call; the CLI can simply be called again.
	MaxWait = 6 * time.Hour
)

// InstalledSocket is where installed nodes put the socket (systemd RuntimeDirectory).
const InstalledSocket = "/run/synus-link/link.sock"

var (
	idRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	// tagRe is the hub's server tag rule (engine-go contracts.NormalizeNodeFleet: lowercase
	// a-z 0-9 _ . -, starting with a letter or digit, at most MaxTagChars).
	tagRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)

	// ErrAuth is returned to peers that are not the agent user.
	ErrAuth = errors.New("not allowed")
	// ErrBusy is returned when too many connections are open.
	ErrBusy = errors.New("too many delegation requests")
)

// ValidID reports whether s is a task or node id.
func ValidID(s string) bool { return idRe.MatchString(s) }

// ValidTag reports whether s is a server tag as the hub accepts it (lowercase).
func ValidTag(s string) bool { return tagRe.MatchString(s) }

// ValidSlug reports whether s is a project slug (lowercase, hyphens).
func ValidSlug(s string) bool { return slugRe.MatchString(s) }

// Request is what the CLI sends.
type Request struct {
	Op          string `json:"op"`
	TaskID      string `json:"task_id,omitempty"`
	Goal        string `json:"goal,omitempty"`
	Target      string `json:"target,omitempty"`
	ProjectSlug string `json:"project_slug,omitempty"`
	ChildID     string `json:"child_task_id,omitempty"`
	TimeoutSec  int    `json:"timeout_sec,omitempty"`
	// Verb, Args and Data are OpPrivileged: the broker verb, its arguments, and the content for
	// verbs that carry some (HasData distinguishes empty content from none).
	Verb    string   `json:"verb,omitempty"`
	Args    []string `json:"args,omitempty"`
	Data    []byte   `json:"data,omitempty"`
	HasData bool     `json:"has_data,omitempty"`
	// Labels, ArgvSHA256 and Command are OpSecretRun: the vault labels, the hex sha256 of the argv joined with
	// NUL, and the argv itself (what the card shows; link recomputes the hash from it).
	Labels     []string `json:"labels,omitempty"`
	ArgvSHA256 string   `json:"argv_sha256,omitempty"`
	Command    []string `json:"command,omitempty"`
	// Cwd is OpSecretRun: the absolute working directory the command will run in (it is part of the approval).
	Cwd string `json:"cwd,omitempty"`
}

// Response is what link answers.
type Response struct {
	OK          bool   `json:"ok"`
	Error       string `json:"error,omitempty"`
	ChildTaskID string `json:"child_task_id,omitempty"`
	NodeID      string `json:"node_id,omitempty"`
	Status      string `json:"status,omitempty"`
	Summary     string `json:"summary,omitempty"`
	// Dir is the task outbox directory (OpOutbox, OpSendFile).
	Dir string `json:"dir,omitempty"`
	// Files are the names uploaded by OpSendFile.
	Files []string `json:"files,omitempty"`
	// Exit and Output are the root operation's result (OpPrivileged); Code is the broker's
	// error code ("denied", "expired", ...) when it did not run or failed.
	Exit   int    `json:"exit,omitempty"`
	Output string `json:"output,omitempty"`
	Code   string `json:"code,omitempty"`
	// Token is the single-use approval token (OpSecretRun).
	Token string `json:"token,omitempty"`
}

// PrivReply is the outcome of one privileged request.
type PrivReply struct {
	Status string // ok | error | denied
	Code   string
	Msg    string
	Exit   int
	Output string
}

// PrivBroker is optionally implemented by the Broker: root operations behind a chat approval.
// It blocks until the user answered and the broker ran the operation (or ctx ends).
type PrivBroker interface {
	Privileged(ctx context.Context, taskID, verb string, args []string, data []byte) (PrivReply, error)
}

// SecretReply is the outcome of one secret_run approval.
type SecretReply struct {
	Status string // ok | error | denied
	Code   string
	Msg    string
	Token  string
}

// SecretBroker is optionally implemented by the Broker: vault exec approvals behind a chat card. It blocks
// until the user answered (or ctx ends).
type SecretBroker interface {
	ApproveSecretRun(ctx context.Context, taskID string, labels []string, argvSHA256 string, argv []string) (SecretReply, error)
}

// SecretBrokerCwd is the SecretBroker that binds the approval to the working directory too; the server prefers it.
type SecretBrokerCwd interface {
	ApproveSecretRunIn(ctx context.Context, taskID string, labels []string, argvSHA256 string, argv []string, cwd string) (SecretReply, error)
}

// Broker is implemented by the link handler.
type Broker interface {
	Delegate(ctx context.Context, taskID, goal, target, slug string) (childID, nodeID string, err error)
	Wait(ctx context.Context, childID string) (status, summary string, err error)
}

// FileBroker is optionally implemented by the Broker: file transfer to the chat.
// The link only ever reads inside the task outbox, never a path the agent names.
type FileBroker interface {
	OutboxDir(taskID string) (string, error)
	SendOutbox(ctx context.Context, taskID string) ([]string, error)
}

// Normalize validates a request and fills defaults (target "auto").
func (r *Request) Normalize() error {
	switch r.Op {
	case OpDelegate:
		r.Goal = strings.TrimSpace(r.Goal)
		if r.Goal == "" {
			return errors.New("goal is required")
		}
		if len(r.Goal) > MaxGoalBytes {
			return fmt.Errorf("goal is too long (max %d bytes)", MaxGoalBytes)
		}
		r.Target = strings.TrimSpace(r.Target)
		if r.Target == "" {
			r.Target = "auto"
		}
		if t, ok := strings.CutPrefix(r.Target, "tag:"); ok {
			// "tag:web": the hub picks the least busy ready server with that tag.
			t = strings.ToLower(strings.TrimSpace(t))
			if !ValidTag(t) {
				return errors.New("tag target must be tag:<name> with 1-32 characters: a-z, 0-9, dot, dash or underscore")
			}
			r.Target = "tag:" + t
		} else if r.Target != "auto" && !ValidID(r.Target) {
			return errors.New("target must be \"auto\", a server id or tag:<name>")
		}
		if r.ProjectSlug != "" && !ValidSlug(r.ProjectSlug) {
			return errors.New("invalid project slug")
		}
		if r.TaskID != "" && !ValidID(r.TaskID) {
			return errors.New("invalid task id")
		}
	case OpOutbox, OpSendFile:
		if r.TaskID != "" && !ValidID(r.TaskID) {
			return errors.New("invalid task id")
		}
	case OpPrivileged:
		if r.Verb == "" || len(r.Verb) > 64 {
			return errors.New("a verb is required")
		}
		if len(r.Args) > 32 {
			return errors.New("too many arguments")
		}
		if r.TaskID != "" && !ValidID(r.TaskID) {
			return errors.New("invalid task id")
		}
	case OpSecretRun:
		if len(r.Labels) == 0 || len(r.Labels) > 16 {
			return errors.New("1 to 16 labels are required")
		}
		for _, l := range r.Labels {
			if strings.TrimSpace(l) == "" || len(l) > 128 {
				return errors.New("invalid label")
			}
		}
		if len(r.Command) == 0 || len(r.Command) > 128 {
			return errors.New("a command is required")
		}
		if len(r.ArgvSHA256) != 64 {
			return errors.New("argv_sha256 is required")
		}
		if len(r.Cwd) > 4096 || strings.ContainsRune(r.Cwd, 0) {
			return errors.New("invalid cwd")
		}
		if r.TaskID != "" && !ValidID(r.TaskID) {
			return errors.New("invalid task id")
		}
	case OpWait:
		if !ValidID(r.ChildID) {
			return errors.New("invalid child task id")
		}
	default:
		return errors.New("unknown operation")
	}
	return nil
}

// Server answers requests on a listener. Auth runs before a single byte is read.
type Server struct {
	Broker Broker
	// Auth decides whether the peer may talk to us (nil = everyone; only for tests).
	Auth func(net.Conn) error
	Log  *slog.Logger
	// MaxConns bounds concurrent connections (default DefaultMaxConns, env MaxConnsEnv).
	// Waits (synus-delegate wait) hold a connection, so this bounds parallel delegations too.
	MaxConns int
}

// DefaultMaxConns is the concurrent-connection cap when Server.MaxConns is unset (contract 6.2).
const (
	DefaultMaxConns = 128
	MaxConnsEnv     = "SYNUS_DELEGATE_MAX_CONNS"
)

// maxConns is s.MaxConns, else SYNUS_DELEGATE_MAX_CONNS, else DefaultMaxConns.
func (s *Server) maxConns() int {
	if s.MaxConns > 0 {
		return s.MaxConns
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(MaxConnsEnv))); err == nil && n > 0 {
		return n
	}
	return DefaultMaxConns
}

// Serve accepts until ctx is done or the listener fails.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() { <-ctx.Done(); _ = ln.Close() }()
	limit := s.maxConns()
	slots := make(chan struct{}, limit)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			if s.Log != nil {
				s.Log.Warn("delegation socket: all connection slots busy; refusing (raise "+MaxConnsEnv+")", "max_conns", limit)
			}
			s.write(c, Response{Error: ErrBusy.Error()})
			_ = c.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			s.handle(ctx, c)
		}()
	}
}

func (s *Server) write(c net.Conn, r Response) {
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	b, _ := json.Marshal(r)
	_, _ = c.Write(append(b, '\n'))
}

func (s *Server) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	if s.Auth != nil {
		if err := s.Auth(c); err != nil {
			if s.Log != nil {
				s.Log.Warn("delegation socket: refused a peer", "error", err)
			}
			s.write(c, Response{Error: ErrAuth.Error()})
			return
		}
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReaderSize(io.LimitReader(c, MaxRequestBytes), 4096)
	line, err := br.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		s.write(c, Response{Error: "empty request"})
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	var req Request
	if json.Unmarshal(line, &req) != nil {
		s.write(c, Response{Error: "invalid request"})
		return
	}
	if err := req.Normalize(); err != nil {
		s.write(c, Response{Error: err.Error()})
		return
	}
	// Cancel the work if the client goes away (CLI killed).
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		var b [1]byte
		_, _ = c.Read(b[:])
		cancel()
	}()
	switch req.Op {
	case OpDelegate:
		dctx, dc := context.WithTimeout(rctx, 60*time.Second)
		defer dc()
		child, node, err := s.Broker.Delegate(dctx, req.TaskID, req.Goal, req.Target, req.ProjectSlug)
		if err != nil {
			s.write(c, Response{Error: err.Error()})
			return
		}
		s.write(c, Response{OK: true, ChildTaskID: child, NodeID: node})
	case OpOutbox, OpSendFile:
		fb, ok := s.Broker.(FileBroker)
		if !ok {
			s.write(c, Response{Error: "this synus-link cannot send files"})
			return
		}
		if req.Op == OpOutbox {
			dir, err := fb.OutboxDir(req.TaskID)
			if err != nil {
				s.write(c, Response{Error: err.Error()})
				return
			}
			s.write(c, Response{OK: true, Dir: dir})
			return
		}
		fctx, fc := context.WithTimeout(rctx, 10*time.Minute)
		defer fc()
		sent, err := fb.SendOutbox(fctx, req.TaskID)
		dir, _ := fb.OutboxDir(req.TaskID)
		if err != nil {
			s.write(c, Response{Error: err.Error(), Dir: dir, Files: sent})
			return
		}
		s.write(c, Response{OK: true, Dir: dir, Files: sent})
	case OpPrivileged:
		pb, ok := s.Broker.(PrivBroker)
		if !ok {
			s.write(c, Response{Error: "this server has no privileged broker"})
			return
		}
		var data []byte
		if req.HasData {
			data = req.Data
			if data == nil {
				data = []byte{}
			}
		}
		pctx, pc := context.WithTimeout(rctx, 30*time.Minute)
		defer pc()
		rep, err := pb.Privileged(pctx, req.TaskID, req.Verb, req.Args, data)
		if err != nil {
			s.write(c, Response{Error: err.Error(), Code: rep.Code, Status: rep.Status})
			return
		}
		s.write(c, Response{OK: rep.Status == "ok", Status: rep.Status, Code: rep.Code, Exit: rep.Exit,
			Output: rep.Output, Summary: rep.Msg, Error: errIf(rep.Status != "ok", rep.Msg)})
	case OpSecretRun:
		sb, ok := s.Broker.(SecretBroker)
		if !ok {
			s.write(c, Response{Error: "this synus-link cannot ask for secret approvals"})
			return
		}
		sctx, sc := context.WithTimeout(rctx, 30*time.Minute)
		defer sc()
		var rep SecretReply
		var err error
		if sc2, ok := s.Broker.(SecretBrokerCwd); ok {
			rep, err = sc2.ApproveSecretRunIn(sctx, req.TaskID, req.Labels, req.ArgvSHA256, req.Command, req.Cwd)
		} else {
			rep, err = sb.ApproveSecretRun(sctx, req.TaskID, req.Labels, req.ArgvSHA256, req.Command)
		}
		if err != nil {
			s.write(c, Response{Error: err.Error(), Code: rep.Code, Status: rep.Status})
			return
		}
		s.write(c, Response{OK: rep.Status == "ok", Status: rep.Status, Code: rep.Code, Token: rep.Token,
			Summary: rep.Msg, Error: errIf(rep.Status != "ok", rep.Msg)})
	case OpWait:
		d := time.Duration(req.TimeoutSec) * time.Second
		if d <= 0 || d > MaxWait {
			d = MaxWait
		}
		wctx, wc := context.WithTimeout(rctx, d)
		defer wc()
		st, sum, err := s.Broker.Wait(wctx, req.ChildID)
		if err != nil {
			s.write(c, Response{ChildTaskID: req.ChildID, Error: err.Error()})
			return
		}
		s.write(c, Response{OK: true, ChildTaskID: req.ChildID, Status: st, Summary: sum})
	}
}

// Call sends one request to the socket and returns the response.
func Call(ctx context.Context, sock string, req Request) (Response, error) {
	var d net.Dialer
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := d.DialContext(dctx, "unix", sock)
	if err != nil {
		return Response{}, fmt.Errorf("cannot reach synus-link at %s (is it running, and are you the agent user?): %w", sock, err)
	}
	defer c.Close()
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return Response{}, err
	}
	// Unblock the read when ctx ends.
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	line, err := bufio.NewReaderSize(io.LimitReader(c, 1<<20), 4096).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, fmt.Errorf("synus-link closed the connection: %w", err)
	}
	var r Response
	if err := json.Unmarshal(line, &r); err != nil {
		return Response{}, errors.New("invalid answer from synus-link")
	}
	return r, nil
}

// SocketCandidates lists where the CLI looks for the socket, best first.
func SocketCandidates(getenv func(string) string) []string {
	var out []string
	if p := strings.TrimSpace(getenv("SYNUS_LINK_SOCK")); p != "" {
		out = append(out, p)
	}
	if h := strings.TrimSpace(getenv("SYNUS_HOME")); h != "" {
		out = append(out, filepath.Join(h, "run", "link.sock"))
	}
	out = append(out, InstalledSocket)
	if u, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(u, ".synus", "run", "link.sock"))
	}
	return out
}

// FindSocket returns the first candidate that exists as a socket, else the first candidate.
func FindSocket(getenv func(string) string) string {
	c := SocketCandidates(getenv)
	for _, p := range c {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	return c[0]
}

// AuthFor builds an Auth function that accepts peers whose uid is in allowed.
// peer returns the peer's uid, or -1 when the platform cannot tell (then only
// the socket's file permissions protect it).
func AuthFor(allowed map[int]bool, peer func(net.Conn) (int, error)) func(net.Conn) error {
	return func(c net.Conn) error {
		uid, err := peer(c)
		if err != nil {
			return fmt.Errorf("peer credentials unavailable: %w", err)
		}
		if uid < 0 {
			return nil
		}
		if !allowed[uid] {
			return fmt.Errorf("uid %d is not the agent user", uid)
		}
		return nil
	}
}

// ListenOptions configure the local socket.
type ListenOptions struct {
	// Path of the socket.
	Path string
	// Group (name) that may reach the socket in addition to the owner; "" = owner only.
	Group string
	// GroupFromPath takes the group from an existing path (the spool dir) when Group is "".
	GroupFromPath string
	// AgentUser is the account allowed to connect besides the user running link
	// (installed nodes: "synus"). Unknown names are ignored.
	AgentUser string
}

// Listening is an open socket with its peer check.
type Listening struct {
	Listener net.Listener
	Auth     func(net.Conn) error
	// Warning is non-empty when the setup is weaker than intended.
	Warning string
}

func errIf(cond bool, msg string) string {
	if !cond {
		return ""
	}
	if msg == "" {
		return "the privileged operation did not succeed"
	}
	return msg
}
