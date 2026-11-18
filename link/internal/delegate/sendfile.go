package delegate

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/synus/link/internal/hubapi"
)

const sendFileUsage = `usage: synus-send-file [--task ID] <path> [<path> ...]

Sends each file to this task's chat as a downloadable attachment (max 20 MB each).
The task id defaults to $SYNUS_TASK_ID. Files are copied into $SYNUS_OUTBOX/<task id>/ (~/synus/outbox/<task id>/ when unset)
and uploaded by synus-link; it works only while the task is running.`

// SendFileMain runs `synus-send-file` / `synus-link send-file`.
func SendFileMain(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runSendFile(ctx, args, getenv, stdout, stderr)
}

// DefaultOutboxRoot is where the agent drops files for the chat: $SYNUS_OUTBOX, else ~/synus/outbox.
func DefaultOutboxRoot(getenv func(string) string) string {
	if d := strings.TrimSpace(getenv("SYNUS_OUTBOX")); d != "" {
		return d
	}
	if u, err := os.UserHomeDir(); err == nil {
		return filepath.Join(u, "synus", "outbox")
	}
	return filepath.Join(os.TempDir(), "synus-outbox")
}

func runSendFile(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("synus-send-file", flag.ContinueOnError)
	fs.SetOutput(stderr)
	task := fs.String("task", getenv("SYNUS_TASK_ID"), "id of the task you are running (default $SYNUS_TASK_ID)")
	sock := fs.String("socket", "", "socket path (default: auto-detected)")
	fs.Usage = func() { fmt.Fprintln(stderr, sendFileUsage) }
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, sendFileUsage)
		return ExitUsage
	}
	if *task != "" && !ValidID(*task) {
		fmt.Fprintln(stderr, "error: invalid task id")
		return ExitUsage
	}
	path := *sock
	if path == "" {
		path = FindSocket(getenv)
	}
	// Ask link where the outbox is, so both sides agree; fall back to the default.
	dir := ""
	if r, err := Call(ctx, path, Request{Op: OpOutbox, TaskID: *task}); err == nil && r.OK {
		dir = r.Dir
	} else if err == nil && r.Error != "" {
		fmt.Fprintln(stderr, "error:", r.Error)
		return ExitError
	}
	if dir == "" {
		if *task == "" {
			fmt.Fprintln(stderr, "error: no task id: pass --task <your task id> (or set SYNUS_TASK_ID)")
			return ExitUsage
		}
		dir = filepath.Join(DefaultOutboxRoot(getenv), *task)
	}
	if err := os.MkdirAll(dir, 0o770); err != nil {
		fmt.Fprintln(stderr, "error: cannot create the outbox:", err)
		return ExitError
	}
	// A looser umask (0022) would leave the task dir 0750: the link could read but not move sent
	// files aside. Keep it group-writable and setgid (best effort; the dir may belong to someone else).
	if fi, err := os.Stat(dir); err == nil && fi.Mode().Perm()&0o070 != 0o070 {
		_ = os.Chmod(dir, 0o770|(fi.Mode()&os.ModeSetgid))
	}
	failed := false
	staged := 0
	for _, p := range fs.Args() {
		if err := stageFile(p, dir); err != nil {
			fmt.Fprintf(stderr, "error: %s: %v\n", p, err)
			failed = true
			continue
		}
		staged++
	}
	if staged == 0 {
		return ExitError
	}
	resp, err := Call(ctx, path, Request{Op: OpSendFile, TaskID: *task})
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		fmt.Fprintln(stderr, "The files are in", dir, "and are sent when synus-link next scans it during the run.")
		return ExitError
	}
	for _, f := range resp.Files {
		fmt.Fprintln(stdout, "sent", f)
	}
	if !resp.OK {
		fmt.Fprintln(stderr, "error:", resp.Error)
		return ExitError
	}
	if failed {
		return ExitError
	}
	return ExitOK
}

// stageFile copies src into the outbox as a complete file (written under a hidden
// name, then renamed, so the link never uploads half a file).
func stageFile(src, dir string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("not a regular file (zip a folder first)")
	}
	if fi.Size() == 0 {
		return fmt.Errorf("file is empty")
	}
	if fi.Size() > hubapi.MaxUploadBytes {
		return fmt.Errorf("file is larger than %d MB", hubapi.MaxUploadBytes>>20)
	}
	abs, _ := filepath.Abs(src)
	if filepath.Dir(abs) == filepath.Clean(dir) {
		return nil // already in the outbox
	}
	name := filepath.Base(src)
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, ".send-*.partial")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, in)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), uniquePath(dir, name))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func uniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		if _, err := os.Lstat(p); err != nil {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
}
