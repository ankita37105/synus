package secretscli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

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
type Approver func(ctx context.Context, labels []string, argvSHA256 string, argv []string, cwd string) (token string, err error)

// Approve is the process-wide approver (tests replace it).
var Approve Approver = DefaultApprover

// DefaultApprover uses SYNUS_SECRETS_APPROVAL_TOKEN when the link placed one in the environment for this
// exact command, else asks synus-link for an approval card over the delegation socket and blocks until the
// user answers.
func DefaultApprover(ctx context.Context, labels []string, argvSHA256 string, argv []string, cwd string) (string, error) {
	if t := strings.TrimSpace(os.Getenv("SYNUS_SECRETS_APPROVAL_TOKEN")); t != "" {
		return t, nil
	}
	return linkApprover(ctx, delegate.FindSocket(os.Getenv), os.Getenv("SYNUS_TASK_ID"), labels, argvSHA256, argv, cwd)
}

// linkApprover is the socket half of DefaultApprover (the socket path is injectable for tests).
func linkApprover(ctx context.Context, sock, taskID string, labels []string, argvSHA256 string, argv []string, cwd string) (string, error) {
	fmt.Fprintln(os.Stderr, "waiting for the user to approve this command in chat...")
	resp, err := delegate.Call(ctx, sock, delegate.Request{Op: delegate.OpSecretRun, TaskID: taskID,
		Labels: labels, ArgvSHA256: argvSHA256, Command: argv, Cwd: cwd})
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
			Type     string   `json:"type"`
			Label    string   `json:"label"`
			Fields   []string `json:"fields"`
			Origin   []string `json:"origins"`
			Username string   `json:"username"`
			Variable string   `json:"variable"`
			Site     string   `json:"site"`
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
		fields := strings.Join(it.Fields, ",")
		if it.Type == "env" {
			site = it.Site
			if it.Variable != "" {
				fields = "$" + it.Variable
			}
		}
		fmt.Fprintf(out, "%-24s %-8s %-30s %s\n", it.Label, it.Type, fields, site)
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

// vaultRun asks vaultd to run cmd with the labelled secrets in its environment (after the user approved this
// exact command) and prints the command's output. The secret values never reach this process: vaultd starts
// the command itself as the agent user, redacts every value (and common encodings) from stdout and stderr, and
// returns only that output and the exit code.
func vaultRun(ctx context.Context, rest []string, stdout, stderr io.Writer) int {
	labels, cmd, err := parseRunArgs(rest)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "error: cannot tell the working directory:", err)
		return 1
	}
	argv := ArgvSHA256(cmd)
	c := vaultd.DefaultClient()
	c.Timeout = 6 * time.Minute // vaultd caps a command at 5
	args := map[string]any{"labels": labels, "argv": cmd, "cwd": cwd, "env": passEnv()}
	var res struct {
		ExitCode  int    `json:"exit_code"`
		Stdout    string `json:"stdout"`
		Stderr    string `json:"stderr"`
		Truncated bool   `json:"truncated"`
	}
	err = c.Do(ctx, "exec_run", args, &res)
	var ve *vaultd.Error
	if errors.As(err, &ve) && ve.Code == "approval_required" {
		tok, aerr := Approve(ctx, labels, argv, cmd, cwd)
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
		err = c.Do(ctx, "exec_run", args, &res)
	}
	if err != nil {
		if errors.As(err, &ve) && (ve.Code == "approval_invalid") {
			fmt.Fprintln(stderr, "error: the approval is not valid for this command:", ve.Msg)
			return ExitDenied
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	_, _ = io.WriteString(stdout, res.Stdout)
	_, _ = io.WriteString(stderr, res.Stderr)
	if res.Truncated {
		fmt.Fprintln(stderr, "note: the output was cut at 2 MiB")
	}
	return res.ExitCode
}

// passEnv is the part of this process's environment vaultd will accept for the command (it applies its own
// allowlist; this just avoids sending the rest).
func passEnv() map[string]string {
	out := map[string]string{}
	for _, k := range []string{"HOME", "LANG", "LANGUAGE", "TERM", "TZ", "USER", "LOGNAME", "TMPDIR", "SHELL"} {
		if v, ok := os.LookupEnv(k); ok {
			out[k] = v
		}
	}
	return out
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
