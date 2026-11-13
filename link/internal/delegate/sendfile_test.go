package delegate

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeFileBroker struct {
	Broker
	dir  string
	sent []string
}

func (f *fakeFileBroker) OutboxDir(task string) (string, error) {
	return filepath.Join(f.dir, task), nil
}
func (f *fakeFileBroker) SendOutbox(_ context.Context, task string) ([]string, error) {
	entries, _ := os.ReadDir(filepath.Join(f.dir, task))
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	f.sent = out
	return out, nil
}

func startFileServer(t *testing.T, b Broker) string {
	t.Helper()
	sock := filepath.Join(os.TempDir(), "synus-sf-"+strings.ReplaceAll(t.Name(), "/", "_")+".sock")
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = os.Remove(sock) })
	go (&Server{Broker: b}).Serve(ctx, ln)
	return sock
}

func TestSendFileCLIStagesFilesAndAsksLink(t *testing.T) {
	out := t.TempDir()
	fb := &fakeFileBroker{dir: out}
	sock := startFileServer(t, fb)
	src := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(src, []byte("PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	var so, se bytes.Buffer
	code := runSendFile(context.Background(), []string{"--task", "t1", "--socket", sock, src, src}, func(string) string { return "" }, &so, &se)
	if code != ExitOK {
		t.Fatalf("code=%d stderr=%s", code, se.String())
	}
	if _, err := os.Stat(filepath.Join(out, "t1", "report.pdf")); err != nil {
		t.Fatal("file not staged in the outbox")
	}
	if _, err := os.Stat(filepath.Join(out, "t1", "report (1).pdf")); err != nil {
		t.Fatal("second copy should get a unique name")
	}
	if !strings.Contains(so.String(), "sent report.pdf") {
		t.Fatalf("stdout: %s", so.String())
	}
	if left, _ := filepath.Glob(filepath.Join(out, "t1", ".send-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestSendFileCLIRejectsBadInput(t *testing.T) {
	out := t.TempDir()
	sock := startFileServer(t, &fakeFileBroker{dir: out})
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	_ = os.WriteFile(empty, nil, 0o644)
	run := func(args ...string) int {
		var so, se bytes.Buffer
		return runSendFile(context.Background(), append([]string{"--task", "t1", "--socket", sock}, args...), func(string) string { return "" }, &so, &se)
	}
	if run() != ExitUsage {
		t.Error("no paths is a usage error")
	}
	if run(empty) != ExitError {
		t.Error("empty file must fail")
	}
	if run(dir) != ExitError {
		t.Error("a directory must fail")
	}
	if run(filepath.Join(dir, "missing")) != ExitError {
		t.Error("missing file must fail")
	}
	var so, se bytes.Buffer
	if runSendFile(context.Background(), []string{"--task", "../x", "f"}, func(string) string { return "" }, &so, &se) != ExitUsage {
		t.Error("bad task id")
	}
}

func TestSendFileUnsupportedBrokerAndOffline(t *testing.T) {
	sock := startFileServer(t, nopBroker{})
	r, err := Call(context.Background(), sock, Request{Op: OpOutbox, TaskID: "t"})
	if err != nil || r.OK || r.Error == "" {
		t.Fatalf("broker without FileBroker must refuse: %+v %v", r, err)
	}
	src := filepath.Join(t.TempDir(), "a.txt")
	_ = os.WriteFile(src, []byte("a"), 0o644)
	var so, se bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := t.TempDir()
	code := runSendFile(ctx, []string{"--task", "t", "--socket", filepath.Join(t.TempDir(), "none.sock"), src},
		func(k string) string {
			if k == "SYNUS_OUTBOX" {
				return out
			}
			return ""
		}, &so, &se)
	if code != ExitError {
		t.Fatalf("offline link is an error, code=%d", code)
	}
	if _, err := os.Stat(filepath.Join(out, "t", "a.txt")); err != nil {
		t.Fatal("file should still be staged for the next scan")
	}
}

type nopBroker struct{}

func (nopBroker) Delegate(context.Context, string, string, string, string) (string, string, error) {
	return "", "", nil
}
func (nopBroker) Wait(context.Context, string) (string, string, error) { return "", "", nil }
