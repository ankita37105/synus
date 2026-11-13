package delegate

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
)

const privUsage = `usage: synus-priv [--task ID] [--data-file PATH|-] <verb> [args...]

Asks the user (an approval card in chat) to run ONE allowlisted operation as root. It blocks until
the user answers, then prints the output. Every call needs its own approval; there is no "always".

verbs:
  apt.update
  apt.install <pkg>...           apt.remove <pkg>...
  systemctl.start|stop|restart|enable|status <unit>
  nginx.site <name> --data-file F    (site config content)      nginx.site_remove <name>
  certbot.cert <domain> [email]
  ufw.allow <port> [tcp|udp]         ufw.deny <port> [tcp|udp]
  file.write <path> [0644|0640|0600] --data-file F|-          file.remove <path>
    (paths are relative to /etc/synus-managed)

Exit codes: 0 ok, 1 error / operation failed, 2 usage, 4 the user denied it. The task id defaults to $SYNUS_TASK_ID.`

// ExitDenied is returned by synus-priv when the user denied the operation.
const ExitDenied = 4

// PrivMain runs `synus-priv` / `synus-link priv`.
func PrivMain(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runPriv(ctx, args, getenv, stdin, stdout, stderr)
}

func runPriv(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("synus-priv", flag.ContinueOnError)
	fs.SetOutput(stderr)
	task := fs.String("task", getenv("SYNUS_TASK_ID"), "id of the task you are running (default $SYNUS_TASK_ID)")
	dataFile := fs.String("data-file", "", "content for verbs that carry some (- = stdin)")
	sock := fs.String("socket", "", "socket path (default: auto-detected)")
	fs.Usage = func() { fmt.Fprintln(stderr, privUsage) }
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, privUsage)
		return ExitUsage
	}
	if *task != "" && !ValidID(*task) {
		fmt.Fprintln(stderr, "error: invalid task id")
		return ExitUsage
	}
	req := Request{Op: OpPrivileged, TaskID: *task, Verb: fs.Arg(0), Args: fs.Args()[1:]}
	if *dataFile != "" {
		var b []byte
		var err error
		if *dataFile == "-" {
			b, err = io.ReadAll(io.LimitReader(stdin, 1<<20+1))
		} else {
			b, err = readLimited(*dataFile, 1<<20+1)
		}
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return ExitError
		}
		if len(b) > 1<<20 {
			fmt.Fprintln(stderr, "error: content is larger than 1 MiB")
			return ExitError
		}
		req.Data, req.HasData = b, true
	}
	path := *sock
	if path == "" {
		path = FindSocket(getenv)
	}
	fmt.Fprintln(stderr, "waiting for the user to approve this in chat...")
	resp, err := Call(ctx, path, req)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return ExitError
	}
	if resp.Output != "" {
		fmt.Fprint(stdout, resp.Output)
		if !strings.HasSuffix(resp.Output, "\n") {
			fmt.Fprintln(stdout)
		}
	}
	if resp.Status == "denied" || resp.Code == "denied" {
		fmt.Fprintln(stderr, "denied: the user did not approve this operation")
		return ExitDenied
	}
	if !resp.OK {
		msg := resp.Error
		if resp.Code != "" {
			msg = strings.TrimSpace(resp.Code + ": " + msg)
		}
		fmt.Fprintln(stderr, "error:", msg)
		if resp.Exit > 0 && resp.Exit < 126 {
			return resp.Exit
		}
		return ExitError
	}
	return ExitOK
}

func readLimited(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, n))
}
