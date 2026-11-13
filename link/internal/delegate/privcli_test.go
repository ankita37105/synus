package delegate

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

type fakePrivBroker struct {
	Broker
	got   Request
	reply PrivReply
}

func (f *fakePrivBroker) Privileged(_ context.Context, task, verb string, args []string, data []byte) (PrivReply, error) {
	f.got = Request{TaskID: task, Verb: verb, Args: args, Data: data, HasData: data != nil}
	return f.reply, nil
}

func runPrivCLI(t *testing.T, b Broker, stdin string, args ...string) (int, string, string) {
	t.Helper()
	sock := startFileServer(t, b)
	var so, se bytes.Buffer
	code := runPriv(context.Background(), append([]string{"--socket", sock}, args...), func(string) string { return "" }, strings.NewReader(stdin), &so, &se)
	return code, so.String(), se.String()
}

func TestPrivCLIOk(t *testing.T) {
	fb := &fakePrivBroker{reply: PrivReply{Status: "ok", Output: "installed"}}
	code, so, se := runPrivCLI(t, fb, "", "--task", "t1", "apt.install", "nginx", "git")
	if code != ExitOK || !strings.Contains(so, "installed") {
		t.Fatalf("code=%d so=%q se=%q", code, so, se)
	}
	if fb.got.Verb != "apt.install" || fb.got.TaskID != "t1" || strings.Join(fb.got.Args, ",") != "nginx,git" || fb.got.HasData {
		t.Fatalf("request: %+v", fb.got)
	}
}

func TestPrivCLIDataFromStdin(t *testing.T) {
	fb := &fakePrivBroker{reply: PrivReply{Status: "ok"}}
	code, _, se := runPrivCLI(t, fb, "server {}\n", "--task", "t1", "--data-file", "-", "nginx.site", "mysite")
	if code != ExitOK {
		t.Fatalf("code=%d se=%s", code, se)
	}
	if string(fb.got.Data) != "server {}\n" || !fb.got.HasData {
		t.Fatalf("data: %q", fb.got.Data)
	}
}

func TestPrivCLIDeniedAndFailed(t *testing.T) {
	fb := &fakePrivBroker{reply: PrivReply{Status: "denied", Code: "denied", Msg: "no", Exit: -1}}
	if code, _, _ := runPrivCLI(t, fb, "", "--task", "t1", "apt.update"); code != ExitDenied {
		t.Fatalf("denied exit = %d", code)
	}
	fb = &fakePrivBroker{reply: PrivReply{Status: "error", Code: "failed", Msg: "apt failed", Exit: 100, Output: "E: boom"}}
	code, so, se := runPrivCLI(t, fb, "", "--task", "t1", "apt.update")
	if code != 100 || !strings.Contains(so, "E: boom") || !strings.Contains(se, "apt failed") {
		t.Fatalf("code=%d so=%q se=%q", code, so, se)
	}
}

func TestPrivCLIUsageAndUnsupportedBroker(t *testing.T) {
	var so, se bytes.Buffer
	if code := runPriv(context.Background(), nil, func(string) string { return "" }, strings.NewReader(""), &so, &se); code != ExitUsage {
		t.Fatalf("code=%d", code)
	}
	// A broker without privileged support answers with an error instead of hanging.
	code, _, se2 := runPrivCLI(t, &fakeFileBroker{}, "", "--task", "t1", "apt.update")
	if code != ExitError || !strings.Contains(se2, "no privileged broker") {
		t.Fatalf("code=%d se=%q", code, se2)
	}
}

func TestPrivRequestNormalize(t *testing.T) {
	if (&Request{Op: OpPrivileged}).Normalize() == nil {
		t.Fatal("verb is required")
	}
	if err := (&Request{Op: OpPrivileged, Verb: "apt.update", TaskID: "t1"}).Normalize(); err != nil {
		t.Fatal(err)
	}
}
