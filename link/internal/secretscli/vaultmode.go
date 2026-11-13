package secretscli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/synus/link/internal/delegate"
	"github.com/synus/link/internal/vaultd"
)

// Exit codes of `synus-secrets run` besides the child's own.
const (
	ExitApproval = 5 // approval_required and no approval could be obtained
	ExitDenied   = 4
)

// ErrDenied means the user said no on the approval card.
var ErrDenied = errors.New("the user denied running this command with the secret")

// Approver obtains a single-use approval token for running argv with the labelled secrets: the user
// approves the exact command on a chat card (synus-link, delegation socket op secret_run), and the link
// then asks vaultd to issue the token. Nothing is read from the vault without that approval.
type Approver func(ctx context.Context, labels []string, argvSHA256 string, argv []string) (token string, err error)

// Approve is the process-wide approver (tests replace it).
var Approve Approver = DefaultApprover

// DefaultApprover uses SYNUS_SECRETS_APPROVAL_TOKEN when the link placed one in the environment for this
// exact command, else asks synus-link for an approval card over the delegation socket and blocks until the
// user answers.
func DefaultApprover(ctx context.Context, labels []string, argvSHA256 string, argv []string) (string, error) {
	if t := strings.TrimSpace(os.Getenv("SYNUS_SECRETS_APPROVAL_TOKEN")); t != "" {
		return t, nil
	}
	return linkApprover(ctx, delegate.FindSocket(os.Getenv), os.Getenv("SYNUS_TASK_ID"), labels, argvSHA256, argv)
}

// linkApprover is the socket half of DefaultApprover (the socket path is injectable for tests).
func linkApprover(ctx context.Context, sock, taskID string, labels []string, argvSHA256 string, argv []string) (string, error) {
	fmt.Fprintln(os.Stderr, "waiting for the user to approve this command in chat...")
	resp, err := delegate.Call(ctx, sock, delegate.Request{Op: delegate.OpSecretRun, TaskID: taskID,
		Labels: labels, ArgvSHA256: argvSHA256, Command: argv})
	if err != nil {
		return "", errors.New("this command needs the user's approval, but synus-link could not be reached: " + err.Error())
	}
	if resp.Status == "denied" || resp.Code == "denied" {
		return "", ErrDenied
	}
	if !resp.OK || resp.Token == "" {
		msg := resp.Error
		if msg == "" {
			msg = "no approval was given"
		}
		return "", errors.New(msg)
	}
	return resp.Token, nil
}

// ArgvSHA256 is the hex SHA-256 of argv joined with NUL: the value bound into an approval.
func ArgvSHA256(argv []string) string { return vaultd.ArgvSHA256(argv) }

func vaultList(out io.Writer, stderr io.Writer) int {
	var res struct {
		Items []struct {
			Type   string   `json:"type"`
			Label  string   `json:"label"`
			Fields []string `json:"fields"`
			Origin []string `json:"origins"`
		} `json:"items"`
	}
	if err := vaultd.DefaultClient().Do(context.Background(), "list", map[string]any{}, &res); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if len(res.Items) == 0 {
		fmt.Fprintln(out, "no credentials stored")
		return 0
	}
	fmt.Fprintf(out, "%-24s %-8s %-30s %s\n", "LABEL", "TYPE", "FIELDS", "SITE")
	for _, it := range res.Items {
		site := strings.Join(it.Origin, ",")
		fmt.Fprintf(out, "%-24s %-8s %-30s %s\n", it.Label, it.Type, strings.Join(it.Fields, ","), site)
	}
	return 0
}

// parseRunArgs accepts `run <label> -- cmd...` and `run --label A [--label B] -- cmd...`.
func parseRunArgs(rest []string) (labels, cmd []string, err error) {
	i := 0
	for i < len(rest) && rest[i] != "--" {
		switch {
		case rest[i] == "--label" || rest[i] == "-l":
			if i+1 >= len(rest) {
				return nil, nil, errors.New("--label needs a value")
			}
			labels = append(labels, rest[i+1])
			i += 2
		case strings.HasPrefix(rest[i], "--label="):
			labels = append(labels, strings.TrimPrefix(rest[i], "--label="))
			i++
		case len(labels) == 0 && !strings.HasPrefix(rest[i], "-"):
			labels = append(labels, rest[i])
			i++
		default:
			// legacy form: the command follows the label without "--"
			cmd = rest[i:]
			i = len(rest)
		}
	}
	if i < len(rest) && rest[i] == "--" {
		cmd = rest[i+1:]
	}
	if len(labels) == 0 || len(cmd) == 0 {
		return nil, nil, errors.New("usage: synus-secrets run --label <label> [--label <label>...] -- <command> [args...]")
	}
	return labels, cmd, nil
}

// vaultRun asks vaultd for the secrets of labels (after approval) and runs cmd with them in
// its environment. The child's stdout and stderr are filtered: every value (and common
// encodings) is replaced with «vault:label.field».
func vaultRun(ctx context.Context, rest []string, stdout, stderr io.Writer) int {
	labels, cmd, err := parseRunArgs(rest)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	argv := ArgvSHA256(cmd)
	c := vaultd.DefaultClient()
	args := map[string]any{"labels": labels, "argv_sha256": argv}
	var res struct {
		Env  map[string]string `json:"env"`
		Refs map[string]string `json:"refs"`
	}
	err = c.Do(ctx, "exec_env", args, &res)
	var ve *vaultd.Error
	if errors.As(err, &ve) && ve.Code == "approval_required" {
		tok, aerr := Approve(ctx, labels, argv, cmd)
		if errors.Is(aerr, ErrDenied) {
			fmt.Fprintln(stderr, "denied: the user did not approve running this command with the secret")
			return ExitDenied
		}
		if aerr != nil || tok == "" {
			msg := "approval is not available"
			if aerr != nil {
				msg = aerr.Error()
			}
			fmt.Fprintln(stderr, "error:", msg)
			return ExitApproval
		}
		args["approval_token"] = tok
		err = c.Do(ctx, "exec_env", args, &res)
	}
	if err != nil {
		if errors.As(err, &ve) && (ve.Code == "approval_invalid") {
			fmt.Fprintln(stderr, "error: the approval is not valid for this command:", ve.Msg)
			return ExitDenied
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	red := vaultd.NewRedactor()
	names := make([]string, 0, len(res.Env))
	for k := range res.Env {
		names = append(names, k)
	}
	sort.Strings(names)
	extra := make([]string, 0, len(names))
	for _, k := range names {
		v := res.Env[k]
		extra = append(extra, k+"="+v)
		marker := res.Refs[k]
		if marker == "" {
			marker = k
		}
		red.Add(marker, v)
	}
	ow, ew := &redactWriter{w: stdout, r: red}, &redactWriter{w: stderr, r: red}
	child := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	child.Env = append(os.Environ(), extra...)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, ow, ew
	runErr := child.Run()
	ow.Flush()
	ew.Flush()
	for i := range extra {
		extra[i] = ""
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintln(stderr, "error:", runErr.Error())
		return 127
	}
	return 0
}

// redactWriter filters a stream line by line. A line longer than maxLine is flushed in
// pieces (a value straddling that boundary could survive; values are far shorter).
type redactWriter struct {
	w   io.Writer
	r   *vaultd.Redactor
	buf []byte
}

const maxLine = 1 << 20

func (rw *redactWriter) Write(p []byte) (int, error) {
	rw.buf = append(rw.buf, p...)
	for {
		i := bytes.IndexByte(rw.buf, '\n')
		if i < 0 {
			break
		}
		if err := rw.emit(rw.buf[:i+1]); err != nil {
			return len(p), err
		}
		rw.buf = rw.buf[i+1:]
	}
	if len(rw.buf) > maxLine {
		if err := rw.emit(rw.buf); err != nil {
			return len(p), err
		}
		rw.buf = nil
	}
	return len(p), nil
}

func (rw *redactWriter) emit(line []byte) error {
	s, _ := rw.r.Redact(string(line))
	_, err := io.WriteString(rw.w, s)
	return err
}

// Flush writes any unterminated tail.
func (rw *redactWriter) Flush() {
	if len(rw.buf) > 0 {
		_ = rw.emit(rw.buf)
		rw.buf = nil
	}
}
