package delegate

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"
)

const usageText = `usage:
  synus-delegate [--task ID] [--target auto|SERVER_ID] [--project SLUG] [--wait] [--timeout 60m] <goal...>
  synus-delegate wait [--timeout 60m] <child_task_id>

Hands an independent sub-task to another of the user's servers. Prints the child task id.
"wait" blocks until the child finishes and prints its status and a short summary.
Goal "-" reads the goal from stdin. The task id defaults to $SYNUS_TASK_ID.`

// Exit codes of the CLI.
const (
	ExitOK     = 0
	ExitError  = 1
	ExitUsage  = 2
	ExitFailed = 3 // wait: the child task did not finish with status done
)

// Main runs `synus-delegate` / `synus-link delegate`. getenv is os.Getenv in production.
func Main(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return run(ctx, args, getenv, stdin, stdout, stderr)
}

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "wait" {
		return runWait(ctx, args[1:], getenv, stdout, stderr)
	}
	fs := flag.NewFlagSet("synus-delegate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	task := fs.String("task", getenv("SYNUS_TASK_ID"), "id of the task you are running (default $SYNUS_TASK_ID)")
	target := fs.String("target", "auto", "auto, a server id, or tag:<name> (least busy server with that tag)")
	project := fs.String("project", "", "project slug (only used if it is pinned to the chosen server)")
	wait := fs.Bool("wait", false, "block until the child finishes and print its result")
	timeout := fs.Duration("timeout", time.Hour, "max time to wait with --wait")
	sock := fs.String("socket", "", "socket path (default: auto-detected)")
	fs.Usage = func() { fmt.Fprintln(stderr, usageText) }
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	goal := strings.Join(fs.Args(), " ")
	if goal == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, MaxGoalBytes+1))
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return ExitError
		}
		goal = string(b)
	}
	if strings.TrimSpace(goal) == "" {
		fmt.Fprintln(stderr, usageText)
		return ExitUsage
	}
	path := *sock
	if path == "" {
		path = FindSocket(getenv)
	}
	resp, err := Call(ctx, path, Request{Op: OpDelegate, TaskID: *task, Goal: goal, Target: *target, ProjectSlug: *project})
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return ExitError
	}
	if !resp.OK {
		fmt.Fprintln(stderr, "error:", resp.Error)
		return ExitError
	}
	fmt.Fprintln(stdout, resp.ChildTaskID)
	if resp.NodeID != "" {
		fmt.Fprintln(stderr, "delegated to server", resp.NodeID)
	}
	if !*wait {
		return ExitOK
	}
	return waitFor(ctx, path, resp.ChildTaskID, *timeout, stdout, stderr)
}

func runWait(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("synus-delegate wait", flag.ContinueOnError)
	fs.SetOutput(stderr)
	timeout := fs.Duration("timeout", time.Hour, "max time to wait")
	sock := fs.String("socket", "", "socket path (default: auto-detected)")
	fs.Usage = func() { fmt.Fprintln(stderr, usageText) }
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, usageText)
		return ExitUsage
	}
	path := *sock
	if path == "" {
		path = FindSocket(getenv)
	}
	return waitFor(ctx, path, fs.Arg(0), *timeout, stdout, stderr)
}

func waitFor(ctx context.Context, sock, child string, timeout time.Duration, stdout, stderr io.Writer) int {
	secs := int(timeout / time.Second)
	if secs < 1 {
		secs = 1
	}
	resp, err := Call(ctx, sock, Request{Op: OpWait, ChildID: child, TimeoutSec: secs})
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return ExitError
	}
	if !resp.OK {
		fmt.Fprintln(stderr, "error:", resp.Error)
		return ExitError
	}
	fmt.Fprintf(stdout, "status: %s\n", resp.Status)
	if resp.Summary != "" {
		fmt.Fprintf(stdout, "\n%s\n", resp.Summary)
	}
	if resp.Status != "done" {
		return ExitFailed
	}
	return ExitOK
}
