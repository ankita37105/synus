package secretscli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/link/internal/delegate"
	"github.com/synus/link/internal/vaultd"
)

func TestHelperProcessPrintsSecret(t *testing.T) {
	// Selected by an argument, not by an environment variable: the daemon starts the command with a fixed
	// environment of its own.
	want := false
	for _, a := range os.Args {
		if a == "HELPER_PRINT_SECRET" {
			want = true
		}
	}
	if !want {
		return
	}
	os.Stdout.WriteString("password=" + os.Getenv("SYNUS_SECRET_GITHUB_MAIN_PASSWORD") + "\n")
	os.Stderr.WriteString("user=" + os.Getenv("SYNUS_SECRET_GITHUB_MAIN_USERNAME") + "\n")
	os.Exit(3)
}

// vaultRig starts one daemon behind two sockets: one seen as the agent, one as the link.
func vaultRig(t *testing.T) (agentSock, linkSock string) {
	t.Helper()
	st, err := vaultd.OpenStore(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	d := vaultd.NewWithStore(vaultd.Config{AgentUID: 1000, LinkUID: 1001}, st)
	d.ExecDial = vaultd.InProcessExecDial // the exec-child runs in-process in tests
	dir, _ := os.MkdirTemp("", "sc")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	start := func(name string, uid int) string {
		s := &vaultd.Server{D: d, Path: filepath.Join(dir, name), PeerFn: func(net.Conn) (vaultd.Peer, error) { return vaultd.Peer{UID: uid, PID: 7}, nil }}
		if err := s.Listen(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() { _ = s.Serve(ctx) }()
		t.Cleanup(func() { cancel(); _ = s.Close() })
		return s.Path
	}
	return start("a.sock", 1000), start("l.sock", 1001)
}

func TestVaultModeRunFiltersOutputAndNeedsApproval(t *testing.T) {
	agentSock, linkSock := vaultRig(t)
	t.Setenv("SYNUS_VAULT_SOCK", agentSock)
	ctx := context.Background()
	const pw = "hunter2-VAULT-SENTINEL"
	if err := (&vaultd.Client{Path: linkSock}).Do(ctx, "put_env", map[string]any{"id": "e1", "label": "GitHub Main",
		"site_url": "https://github.com", "username": "octo-user", "password": pw}, nil); err != nil {
		t.Fatal(err)
	}
	if !vaultd.Installed() {
		t.Fatal("Installed() false with a live socket")
	}

	// list: labels and field names, never values.
	var out, errb bytes.Buffer
	if code := Main("", []string{"list"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "GitHub Main") ||
		!strings.Contains(out.String(), "password") || strings.Contains(out.String(), pw) || strings.Contains(out.String(), "octo-user") {
		t.Fatalf("%d %s %s", code, out.String(), errb.String())
	}

	cmd := []string{"--label", "GitHub Main", "--", os.Args[0], "-test.run=TestHelperProcessPrintsSecret", "HELPER_PRINT_SECRET"}

	// No approval available: refused, the helper never runs.
	oldApprove := Approve
	defer func() { Approve = oldApprove }()
	Approve = DefaultApprover
	t.Setenv("SYNUS_SECRETS_APPROVAL_TOKEN", "")
	out.Reset()
	errb.Reset()
	if code := Main("", append([]string{"run"}, cmd...), &out, &errb); code != ExitApproval || out.Len() != 0 {
		t.Fatalf("code %d out=%q err=%q", code, out.String(), errb.String())
	}

	// Approved by the link: the child runs with the value, its output is filtered.
	var gotLabels []string
	Approve = func(ctx context.Context, labels []string, argvSHA string, argv []string, cwd string) (string, error) {
		gotLabels = labels
		return issueAs(t, ctx, linkSock, labels, argv, cwd), nil
	}
	out.Reset()
	errb.Reset()
	code := Main("", append([]string{"run"}, cmd...), &out, &errb)
	if code != 3 {
		t.Fatalf("child exit code lost: %d err=%s", code, errb.String())
	}
	if len(gotLabels) != 1 || gotLabels[0] != "GitHub Main" {
		t.Fatalf("%v", gotLabels)
	}
	if strings.Contains(out.String(), pw) || strings.Contains(errb.String(), "octo-user") {
		t.Fatalf("child output leaked: %q / %q", out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "«vault:GitHub Main.password»") || !strings.Contains(errb.String(), "«vault:GitHub Main.username»") {
		t.Fatalf("not redacted: %q / %q", out.String(), errb.String())
	}
}

// issueAs is what synus-link does after the user approved: ask vaultd for the token for exactly this command.
func issueAs(t *testing.T, ctx context.Context, linkSock string, labels, argv []string, cwd string) string {
	t.Helper()
	b, err := vaultd.InspectExec(argv, cwd, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Tok string `json:"approval_token"`
	}
	if err := (&vaultd.Client{Path: linkSock}).Do(ctx, "approval_issue", map[string]any{"labels": labels, "argv": argv,
		"cwd": cwd, "expect": b}, &res); err != nil {
		t.Fatal(err)
	}
	return res.Tok
}

// The agent can never read the values itself: exec_env is gone and a token is only good for exec_run, which
// returns redacted output.
func TestAgentCannotReadValuesAfterApproval(t *testing.T) {
	agentSock, linkSock := vaultRig(t)
	ctx := context.Background()
	const pw = "hunter2-AGENT-SENTINEL"
	if err := (&vaultd.Client{Path: linkSock}).Do(ctx, "put_env", map[string]any{"id": "e1", "label": "GitHub Main",
		"site_url": "https://github.com", "username": "octo", "password": pw}, nil); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	argv := []string{os.Args[0], "-test.run=TestHelperProcessPrintsSecret", "HELPER_PRINT_SECRET"}
	tok := issueAs(t, ctx, linkSock, []string{"GitHub Main"}, argv, cwd)
	var res map[string]any
	err := (&vaultd.Client{Path: agentSock}).Do(ctx, "exec_env", map[string]any{"labels": []string{"GitHub Main"},
		"argv_sha256": ArgvSHA256(argv), "approval_token": tok}, &res)
	var ve *vaultd.Error
	if !errors.As(err, &ve) || ve.Code != "unauthorized_peer" || len(res) != 0 {
		t.Fatalf("exec_env must be closed to the agent: %v %v", err, res)
	}
	// The token survived (exec_env never looked at it) and works for the approved command only.
	var run struct {
		Stdout string `json:"stdout"`
	}
	if err := (&vaultd.Client{Path: agentSock}).Do(ctx, "exec_run", map[string]any{"labels": []string{"GitHub Main"},
		"argv": argv, "cwd": cwd, "approval_token": tok}, &run); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(run.Stdout, pw) || !strings.Contains(run.Stdout, "«vault:GitHub Main.password»") {
		t.Fatalf("%q", run.Stdout)
	}
}

func TestParseRunArgs(t *testing.T) {
	l, c, err := parseRunArgs([]string{"X", "--", "echo", "hi"})
	if err != nil || len(l) != 1 || l[0] != "X" || len(c) != 2 {
		t.Fatal(l, c, err)
	}
	l, c, err = parseRunArgs([]string{"--label", "A", "--label=B", "--", "ls"})
	if err != nil || len(l) != 2 || c[0] != "ls" {
		t.Fatal(l, c, err)
	}
	if _, _, err := parseRunArgs([]string{"--label", "A"}); err == nil {
		t.Fatal("missing command accepted")
	}
}

func TestArgvHashBindsEveryArgument(t *testing.T) {
	a, b := ArgvSHA256([]string{"curl", "https://x"}), ArgvSHA256([]string{"curl", "https://y"})
	if a == b || len(a) != 64 || ArgvSHA256([]string{"curl", "https://x"}) != a {
		t.Fatal("argv hash")
	}
	if ArgvSHA256([]string{"a b"}) == ArgvSHA256([]string{"a", "b"}) {
		t.Fatal("argument boundaries not bound")
	}
}

func storeDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

type fakeLink struct {
	reply delegate.SecretReply
	got   delegate.Request
}

func (f *fakeLink) Delegate(context.Context, string, string, string, string) (string, string, error) {
	return "", "", nil
}
func (f *fakeLink) Wait(context.Context, string) (string, string, error) { return "", "", nil }
func (f *fakeLink) ApproveSecretRun(ctx context.Context, task string, labels []string, sha string, argv []string) (delegate.SecretReply, error) {
	return f.ApproveSecretRunIn(ctx, task, labels, sha, argv, "")
}
func (f *fakeLink) ApproveSecretRunIn(_ context.Context, task string, labels []string, sha string, argv []string, cwd string) (delegate.SecretReply, error) {
	f.got = delegate.Request{TaskID: task, Labels: labels, ArgvSHA256: sha, Command: argv, Cwd: cwd}
	return f.reply, nil
}

func serveFakeLink(t *testing.T, f *fakeLink) string {
	t.Helper()
	dir, _ := os.MkdirTemp("", "dl")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "l.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = (&delegate.Server{Broker: f}).Serve(ctx, ln) }()
	return sock
}

func TestLinkApproverAsksTheLinkAndMapsAnswers(t *testing.T) {
	argv := []string{"curl", "https://api.shop.example/orders"}
	sha := ArgvSHA256(argv)

	f := &fakeLink{reply: delegate.SecretReply{Status: "ok", Token: "TOK-1"}}
	sock := serveFakeLink(t, f)
	tok, err := linkApprover(context.Background(), sock, "task-9", []string{"Shop API"}, sha, argv, "/work")
	if err != nil || tok != "TOK-1" {
		t.Fatalf("%q %v", tok, err)
	}
	// The link got the exact command, labels and hash it is to show and bind.
	if f.got.TaskID != "task-9" || f.got.ArgvSHA256 != sha || strings.Join(f.got.Command, " ") != strings.Join(argv, " ") || f.got.Labels[0] != "Shop API" || f.got.Cwd != "/work" {
		t.Fatalf("%+v", f.got)
	}

	f.reply = delegate.SecretReply{Status: "denied", Code: "denied", Msg: "no"}
	if _, err := linkApprover(context.Background(), sock, "", []string{"Shop API"}, sha, argv, "/work"); !errors.Is(err, ErrDenied) {
		t.Fatalf("denial lost: %v", err)
	}
	f.reply = delegate.SecretReply{Status: "error", Code: "expired", Msg: "the user did not answer in time"}
	if _, err := linkApprover(context.Background(), sock, "", []string{"Shop API"}, sha, argv, "/work"); err == nil || errors.Is(err, ErrDenied) ||
		!strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("%v", err)
	}
	// Link not running.
	if _, err := linkApprover(context.Background(), filepath.Join(t.TempDir(), "none.sock"), "", []string{"X"}, sha, argv, "/work"); err == nil ||
		!strings.Contains(err.Error(), "could not be reached") {
		t.Fatalf("%v", err)
	}
}

func TestRunExitsWithDeniedWhenTheUserSaysNo(t *testing.T) {
	agentSock, linkSock := vaultRig(t)
	t.Setenv("SYNUS_VAULT_SOCK", agentSock)
	if err := (&vaultd.Client{Path: linkSock}).Do(context.Background(), "put_env", map[string]any{"id": "e1", "label": "GitHub Main",
		"site_url": "https://github.com", "username": "u", "password": "p"}, nil); err != nil {
		t.Fatal(err)
	}
	old := Approve
	defer func() { Approve = old }()
	Approve = func(context.Context, []string, string, []string, string) (string, error) { return "", ErrDenied }
	var out, errb bytes.Buffer
	if code := Main("", []string{"run", "--label", "GitHub Main", "--", os.Args[0], "hi"}, &out, &errb); code != ExitDenied ||
		out.Len() != 0 || !strings.Contains(errb.String(), "denied") {
		t.Fatalf("%d %q %q", code, out.String(), errb.String())
	}
}
