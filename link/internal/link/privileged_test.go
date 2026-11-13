package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newPrivSpool(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"new", "requests", "approvals", "responses"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestPrivValidateRefusesNonAllowlisted(t *testing.T) {
	bad := []PrivRequest{
		{Verb: "shell", Args: []string{"rm -rf /"}},
		{Verb: "sudo"},
		{Verb: "apt.purge", Args: []string{"nginx"}},
		{Verb: "systemctl.mask", Args: []string{"nginx.service"}},
		{Verb: "file.read", Args: []string{"x"}},
		{Verb: ""},
	}
	for _, r := range bad {
		if err := ValidatePrivRequest(r); !errors.Is(err, ErrPrivVerbNotAllowed) {
			t.Errorf("%q: want ErrPrivVerbNotAllowed, got %v", r.Verb, err)
		}
	}
}

func TestPrivValidateArgs(t *testing.T) {
	ok := []PrivRequest{
		{Verb: "apt.install", Args: []string{"nginx", "libssl3", "g++"}},
		{Verb: "apt.update"},
		{Verb: "apt.remove", Args: []string{"nginx"}},
		{Verb: "systemctl.restart", Args: []string{"nginx.service"}},
		{Verb: "systemctl.status", Args: []string{"php8.3-fpm.service"}},
		{Verb: "systemctl.enable", Args: []string{"synus-managed-myapp.service"}},
		{Verb: "nginx.site", Args: []string{"example.com"}, Data: []byte("server {}\n")},
		{Verb: "nginx.site_remove", Args: []string{"example.com"}},
		{Verb: "certbot.cert", Args: []string{"app.example.com", "me@example.com"}},
		{Verb: "ufw.allow", Args: []string{"443", "tcp"}},
		{Verb: "ufw.deny", Args: []string{"8080"}},
		{Verb: "file.write", Args: []string{"systemd/synus-managed-myapp.service", "0644"}, Data: []byte("[Service]\n")},
		{Verb: "file.write", Args: []string{"empty.txt"}, Data: []byte{}},
		{Verb: "file.remove", Args: []string{"app/config.env"}},
	}
	for _, r := range ok {
		if err := ValidatePrivRequest(r); err != nil {
			t.Errorf("%s %v: unexpected %v", r.Verb, r.Args, err)
		}
	}
	bad := []PrivRequest{
		{Verb: "apt.install"},
		{Verb: "apt.install", Args: []string{"-oAPT::Update::Pre-Invoke=sh"}},
		{Verb: "apt.install", Args: []string{"./evil.deb"}},
		{Verb: "apt.install", Args: []string{"nginx=1.0"}},
		{Verb: "apt.remove", Args: []string{"openssh-server"}},
		{Verb: "apt.remove", Args: []string{"linux-image-6.8.0-1-generic"}},
		{Verb: "apt.update", Args: []string{"x"}},
		{Verb: "systemctl.stop", Args: []string{"ssh.service"}},
		{Verb: "systemctl.stop", Args: []string{"synus-link.service"}},
		{Verb: "systemctl.restart", Args: []string{"synus-agent.service"}},
		{Verb: "systemctl.start", Args: []string{"nginx"}},
		{Verb: "systemctl.start", Args: []string{"nginx.service", "x"}},
		{Verb: "nginx.site", Args: []string{"../../etc/passwd"}, Data: []byte("x")},
		{Verb: "nginx.site", Args: []string{"ok"}},
		{Verb: "certbot.cert", Args: []string{"*.example.com"}},
		{Verb: "certbot.cert", Args: []string{"localhost"}},
		{Verb: "ufw.allow", Args: []string{"0"}},
		{Verb: "ufw.allow", Args: []string{"70000"}},
		{Verb: "ufw.allow", Args: []string{"+22"}},
		{Verb: "ufw.allow", Args: []string{"22", "icmp"}},
		{Verb: "ufw.deny", Args: []string{"22"}},
		{Verb: "file.write", Args: []string{"../etc/shadow"}, Data: []byte("x")},
		{Verb: "file.write", Args: []string{"/etc/shadow"}, Data: []byte("x")},
		{Verb: "file.write", Args: []string{"a/.hidden"}, Data: []byte("x")},
		{Verb: "file.write", Args: []string{"a", "0777"}, Data: []byte("x")},
		{Verb: "file.write", Args: []string{"a"}},
		{Verb: "file.remove", Args: []string{"a"}, Data: []byte("x")},
		{Verb: "apt.install", Args: []string{"nginx\nverb=apt.remove"}},
	}
	for _, r := range bad {
		if err := ValidatePrivRequest(r); !errors.Is(err, ErrPrivBadArgs) {
			t.Errorf("%s %q: want ErrPrivBadArgs, got %v", r.Verb, r.Args, err)
		}
	}
}

func TestPrivNothingRunsWithoutApproval(t *testing.T) {
	spool := newPrivSpool(t)
	b := NewPrivBroker(spool)
	p, err := b.Prepare(PrivRequest{Verb: "apt.install", Args: []string{"nginx"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Summary != "Install system packages as root: nginx" {
		t.Fatalf("summary %q", p.Summary)
	}
	// Prepared but unanswered: nothing reaches the broker.
	for _, d := range []string{"requests", "approvals", "new"} {
		if got := listDir(t, filepath.Join(spool, d)); len(got) != 0 {
			t.Fatalf("%s not empty before approval: %v", d, got)
		}
	}
	// "session" and "always" are not valid for root actions, and leave the request pending.
	for _, c := range []string{"session", "always", "approve", ""} {
		if err := b.Resolve(p.ID, c, "apr-1"); !errors.Is(err, ErrPrivChoice) {
			t.Fatalf("choice %q: want ErrPrivChoice, got %v", c, err)
		}
	}
	if got := listDir(t, filepath.Join(spool, "requests")); len(got) != 0 {
		t.Fatalf("request queued without approval: %v", got)
	}
	// Deny drops it; nothing is written and it cannot be approved afterwards.
	if err := b.Resolve(p.ID, "deny", "apr-1"); !errors.Is(err, ErrPrivDenied) {
		t.Fatalf("deny: %v", err)
	}
	if err := b.Resolve(p.ID, "once", "apr-1"); !errors.Is(err, ErrPrivUnknown) {
		t.Fatalf("approve after deny: %v", err)
	}
	if got := listDir(t, filepath.Join(spool, "requests")); len(got) != 0 {
		t.Fatalf("request queued after deny: %v", got)
	}
	// Unknown ids are refused.
	if err := b.Resolve("r0123456789abcdef", "once", "apr-1"); !errors.Is(err, ErrPrivUnknown) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestPrivApproveWritesBoundSingleUseGrant(t *testing.T) {
	spool := newPrivSpool(t)
	b := NewPrivBroker(spool)
	now := time.Unix(1_800_000_000, 0)
	b.Now = func() time.Time { return now }
	p, err := b.Prepare(PrivRequest{Verb: "file.write", Args: []string{"app/site.conf"}, Data: []byte("hello\n")})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Resolve(p.ID, "once", "task-1:apr-7"); err != nil {
		t.Fatal(err)
	}
	// Second answer for the same request: already consumed.
	if err := b.Resolve(p.ID, "once", "task-1:apr-7"); !errors.Is(err, ErrPrivUnknown) {
		t.Fatalf("second approve: %v", err)
	}
	reqs := listDir(t, filepath.Join(spool, "requests"))
	grants := listDir(t, filepath.Join(spool, "approvals"))
	if len(reqs) != 1 || reqs[0] != p.ID+".req" || len(grants) != 1 {
		t.Fatalf("requests %v approvals %v", reqs, grants)
	}
	if got := listDir(t, filepath.Join(spool, "new")); len(got) != 0 {
		t.Fatalf("staging not empty: %v", got)
	}
	raw, _ := os.ReadFile(filepath.Join(spool, "requests", reqs[0]))
	want := "synus-broker-request v1\nid=" + p.ID + "\nverb=file.write\narg=app/site.conf\ndata=aGVsbG8K\napproval=" + grants[0] + "\n"
	if string(raw) != want {
		t.Fatalf("request:\n%s\nwant:\n%s", raw, want)
	}
	g, _ := os.ReadFile(filepath.Join(spool, "approvals", grants[0]))
	wantG := "synus-broker-approval v1\nrequest_id=" + p.ID + "\nrequest_sha256=" + p.Digest() +
		"\nexpires=1800000600\nref=task-1:apr-7\n"
	if string(g) != wantG {
		t.Fatalf("grant:\n%s\nwant:\n%s", g, wantG)
	}
	if len(grants[0]) < 22 {
		t.Fatalf("approval id too short: %q", grants[0])
	}
}

// The broker test suite (deploy/node/broker/test-broker.sh) hashes the same bytes and expects the same
// digest, so the two sides agree on the canonical form.
func TestPrivCanonicalGolden(t *testing.T) {
	body := privCanonical("r0123456789abcdef", PrivRequest{Verb: "apt.install", Args: []string{"nginx", "curl"}})
	want := "synus-broker-request v1\nid=r0123456789abcdef\nverb=apt.install\narg=nginx\narg=curl\n"
	if string(body) != want {
		t.Fatalf("canonical %q", body)
	}
	p := &PrivPending{body: body}
	if got := p.Digest(); got != privGoldenDigest {
		t.Fatalf("digest %s, want %s", got, privGoldenDigest)
	}
}

const privGoldenDigest = "34545c276b215f94329d7cfd7636a524deb3671933e42cb01463af304416d577"

func TestPrivPendingExpires(t *testing.T) {
	b := NewPrivBroker(newPrivSpool(t))
	now := time.Unix(1_800_000_000, 0)
	b.Now = func() time.Time { return now }
	p, err := b.Prepare(PrivRequest{Verb: "apt.update"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(privPendingTTL + time.Second)
	if err := b.Resolve(p.ID, "once", "a"); !errors.Is(err, ErrPrivUnknown) {
		t.Fatalf("expired: %v", err)
	}
}

func TestPrivResult(t *testing.T) {
	spool := newPrivSpool(t)
	b := NewPrivBroker(spool)
	id := "r0123456789abcdef"
	if _, ok, err := b.Result(id); ok || err != nil {
		t.Fatalf("before: ok=%v err=%v", ok, err)
	}
	res := "synus-broker-result v1\nid=" + id + "\nstatus=refused\ncode=approval_missing\nexit=-1\nmessage=no grant\n"
	_ = os.WriteFile(filepath.Join(spool, "responses", id+".out"), []byte("some output"), 0o600)
	_ = os.WriteFile(filepath.Join(spool, "responses", id+".result"), []byte(res), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r, err := b.Wait(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.OK() || r.Status != "refused" || r.Code != "approval_missing" || r.Exit != -1 || r.Output != "some output" {
		t.Fatalf("result %+v", r)
	}
	if _, _, err := b.Result("../../etc/passwd"); err == nil {
		t.Fatal("path traversal in request id accepted")
	}
}

// TestPrivBrokerEndToEnd runs the real broker script against requests written by PrivBroker (Linux only;
// apt/systemctl/ufw are fakes).
func TestPrivBrokerEndToEnd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the broker is a Linux script")
	}
	script, _ := filepath.Abs(filepath.Join("..", "..", "..", "deploy", "node", "broker", "synus-broker"))
	if _, err := os.Stat(script); err != nil {
		t.Skip("broker script not found")
	}
	for _, tool := range []string{"bash", "flock", "sha256sum", "base64", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	u, _ := user.Current()
	spool := newPrivSpool(t)
	state := t.TempDir()
	fake := t.TempDir()
	logf := filepath.Join(fake, "calls")
	fakeCmd := filepath.Join(fake, "cmd")
	_ = os.WriteFile(fakeCmd, []byte("#!/bin/sh\necho \"$0 $*\" >> "+logf+"\necho ran\n"), 0o755)
	run := func() {
		cmd := exec.Command("bash", script)
		cmd.Env = append(os.Environ(),
			"SYNUS_BROKER_SPOOL="+spool, "SYNUS_BROKER_STATE="+state, "SYNUS_BROKER_CLIENT="+u.Username,
			"SYNUS_BROKER_APT_GET="+fakeCmd, "SYNUS_BROKER_SYSTEMCTL="+fakeCmd, "SYNUS_BROKER_UFW="+fakeCmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("broker: %v\n%s", err, out)
		}
	}
	b := NewPrivBroker(spool)
	p, err := b.Prepare(PrivRequest{Verb: "apt.install", Args: []string{"nginx"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Resolve(p.ID, "once", "apr-1"); err != nil {
		t.Fatal(err)
	}
	run()
	r, ok, err := b.Result(p.ID)
	if err != nil || !ok || !r.OK() {
		t.Fatalf("result %+v ok=%v err=%v", r, ok, err)
	}
	calls, _ := os.ReadFile(logf)
	if !strings.Contains(string(calls), "install --no-install-recommends nginx") {
		t.Fatalf("apt not called: %s", calls)
	}
}

func TestPrivRefusesUnshowableContent(t *testing.T) {
	big := []byte(strings.Repeat("a", PrivMaxCardData+1))
	for name, r := range map[string]PrivRequest{
		"too big for card":   {Verb: "nginx.site", Args: []string{"example.com"}, Data: big},
		"hostile tail":       {Verb: "file.write", Args: []string{"a.conf"}, Data: append([]byte(strings.Repeat("# ok\n", 1000)), []byte("alias /root/;\n")...)},
		"bidi override data": {Verb: "file.write", Args: []string{"a.conf"}, Data: []byte("x ‮;toor/ saila")},
		"bidi isolate data":  {Verb: "file.write", Args: []string{"a.conf"}, Data: []byte("x ⁦y")},
		"lrm data":           {Verb: "file.write", Args: []string{"a.conf"}, Data: []byte("x‎y")},
		"control data":       {Verb: "file.write", Args: []string{"a.conf"}, Data: []byte("x\x1b[2Jy")},
		"carriage return":    {Verb: "file.write", Args: []string{"a.conf"}, Data: []byte("good\rbad")},
		"nul data":           {Verb: "file.write", Args: []string{"a.conf"}, Data: []byte("a\x00b")},
		"invalid utf8":       {Verb: "file.write", Args: []string{"a.conf"}, Data: []byte{0xff, 0xfe}},
		"bidi arg":           {Verb: "apt.install", Args: []string{"nginx‮"}},
		"lrm arg":            {Verb: "certbot.cert", Args: []string{"example.com", "a‎@example.com"}},
	} {
		if err := ValidatePrivRequest(r); !errors.Is(err, ErrPrivBadArgs) {
			t.Errorf("%s: want ErrPrivBadArgs, got %v", name, err)
		}
	}
	ok := PrivRequest{Verb: "file.write", Args: []string{"a.conf"}, Data: []byte("line1\n\tindented é\n" + strings.Repeat("a", PrivMaxCardData-20))}
	if err := ValidatePrivRequest(ok); err != nil {
		t.Errorf("tabs, newlines and unicode within the limit must pass: %v", err)
	}
}

func TestPrivCardShowsFullContentSizeAndHash(t *testing.T) {
	b := NewPrivBroker(t.TempDir())
	data := []byte("server {\n\tlisten 80;\n}\n")
	p, err := b.Prepare(PrivRequest{Verb: "nginx.site", Args: []string{"example.com"}, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	a := p.Action()
	sum := sha256.Sum256(data)
	if a.Detail != string(data) || a.Size != len(data) || a.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("card payload: %+v", a)
	}
	exact := PrivRequest{Verb: "file.write", Args: []string{"x"}, Data: []byte(strings.Repeat("b", PrivMaxCardData))}
	p, err = b.Prepare(exact)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Action(); len(got.Detail) != PrivMaxCardData || strings.Contains(got.Detail, "...") {
		t.Errorf("content at the limit must be shown whole, got %d bytes", len(got.Detail))
	}
}
