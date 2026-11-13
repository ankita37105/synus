package provision

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/synus/hub/internal/contracts"
)

// ---- SSRF host validation ----

func TestValidateHostTable(t *testing.T) {
	resolver := func(m map[string][]string) Resolver {
		return func(_ context.Context, host string) ([]net.IP, error) {
			ips, ok := m[host]
			if !ok {
				return nil, errors.New("no such host")
			}
			var out []net.IP
			for _, s := range ips {
				out = append(out, net.ParseIP(s))
			}
			return out, nil
		}
	}
	dns := resolver(map[string][]string{
		"vps.example.com":    {"93.184.216.34"},
		"mixed.example.com":  {"93.184.216.34", "10.0.0.5"},
		"rebind.example.com": {"127.0.0.1"},
		"meta.example.com":   {"169.254.169.254"},
		"v6.example.com":     {"2606:2800:220:1:248:1893:25c8:1946"},
		"v6priv.example.com": {"fd00::1"},
		"mapped.example.com": {"::ffff:10.1.2.3"},
		"empty.example.com":  {},
	})
	cases := []struct {
		name    string
		host    string
		port    int
		allowed bool
	}{
		{"public name", "vps.example.com", 22, true},
		{"public ip", "93.184.216.34", 22, true},
		{"public ipv6", "2606:2800:220:1:248:1893:25c8:1946", 22, true},
		{"high port", "93.184.216.34", 2222, true},
		{"loopback v4", "127.0.0.1", 22, false},
		{"loopback v4 other", "127.1.2.3", 22, false},
		{"loopback v6", "::1", 22, false},
		{"unspecified", "0.0.0.0", 22, false},
		{"rfc1918 10", "10.1.2.3", 22, false},
		{"rfc1918 172", "172.16.0.1", 22, false},
		{"rfc1918 192", "192.168.1.1", 22, false},
		{"cgnat", "100.64.0.1", 22, false},
		{"link local", "169.254.1.1", 22, false},
		{"cloud metadata ip", "169.254.169.254", 22, false},
		{"unique local v6", "fd12:3456::1", 22, false},
		{"link local v6", "fe80::1", 22, false},
		{"v4 mapped private", "::ffff:10.0.0.1", 22, false},
		{"nat64", "64:ff9b::7f00:1", 22, false},
		{"6to4", "2002:7f00:1::1", 22, false},
		{"multicast", "224.0.0.1", 22, false},
		{"broadcast", "255.255.255.255", 22, false},
		{"test-net", "192.0.2.10", 22, false},
		{"localhost name", "localhost", 22, false},
		{"sub localhost", "foo.localhost", 22, false},
		{"metadata name", "metadata.google.internal", 22, false},
		{"internal suffix", "db.internal", 22, false},
		{"local suffix", "printer.local", 22, false},
		{"name to loopback", "rebind.example.com", 22, false},
		{"name to metadata", "meta.example.com", 22, false},
		{"name mixed public+private", "mixed.example.com", 22, false},
		{"name to private v6", "v6priv.example.com", 22, false},
		{"name to mapped private", "mapped.example.com", 22, false},
		{"unresolvable", "nope.example.com", 22, false},
		{"empty answer", "empty.example.com", 22, false},
		{"empty host", "", 22, false},
		{"url instead of host", "http://evil.example.com", 22, false},
		{"userinfo", "a@b.example.com", 22, false},
		{"whitespace", "a b", 22, false},
		{"decimal ip", "2130706433", 22, false}, // resolver has no answer; real resolvers return 127.0.0.1 which is then denied
		{"smtp port", "93.184.216.34", 25, false},
		{"http port", "93.184.216.34", 80, false},
		{"https port", "93.184.216.34", 443, false},
		{"port zero", "93.184.216.34", 0, false},
		{"port too big", "93.184.216.34", 70000, false},
	}
	p := HostPolicy{Resolver: dns}
	for _, c := range cases {
		_, err := p.Validate(context.Background(), c.host, c.port)
		if c.allowed && err != nil {
			t.Errorf("%s: unexpectedly denied: %v", c.name, err)
		}
		if !c.allowed {
			if err == nil {
				t.Errorf("%s: unexpectedly allowed", c.name)
			} else if !errors.Is(err, ErrHostDenied) {
				t.Errorf("%s: error %v is not ErrHostDenied", c.name, err)
			}
		}
	}
	// Dev switch: private targets pass (ports are still validated).
	dev := HostPolicy{AllowPrivate: true, Resolver: dns}
	if _, err := dev.Validate(context.Background(), "127.0.0.1", 22); err != nil {
		t.Errorf("AllowPrivate should allow loopback: %v", err)
	}
	if _, err := dev.Validate(context.Background(), "127.0.0.1", 25); err == nil {
		t.Errorf("AllowPrivate must still validate the port")
	}
}

func TestValidatePinsResolvedIP(t *testing.T) {
	p := HostPolicy{Resolver: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("2606:2800:220:1::1"), net.ParseIP("93.184.216.34")}, nil
	}}
	ip, err := p.Validate(context.Background(), "x.example.com", 22)
	if err != nil || ip.String() != "93.184.216.34" {
		t.Fatalf("got %v, %v; want the IPv4 address", ip, err)
	}
}

// ---- redaction ----

func TestRedactor(t *testing.T) {
	r := NewRedactor("hunter2hunter2", "my-passphrase", "snj_ABCDEFGH12345678")
	cases := []struct{ in, mustNot string }{
		{"sudo: password is hunter2hunter2 ok", "hunter2hunter2"},
		{"passphrase my-passphrase", "my-passphrase"},
		{"token snj_ABCDEFGH12345678 used", "snj_ABCDEFGH12345678"},
		{"Authorization: Bearer abc.def.ghi", "abc.def.ghi"},
		{"password=SuperSecret99", "SuperSecret99"},
		{"API_KEY: sk-live-abcdefghijklmnop", "sk-live-abcdefghijklmnop"},
		{"-----BEGIN OPENSSH PRIVATE KEY-----", "BEGIN OPENSSH"},
		{"b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW", "b3BlbnNzaC1rZXktdjEAAAAABG5vbmU"},
		{"node token snt_Zm9vYmFyYmF6cXV4", "snt_Zm9vYmFyYmF6cXV4"},
	}
	for _, c := range cases {
		out := r.Line(c.in)
		if strings.Contains(out, c.mustNot) {
			t.Errorf("Line(%q) = %q still contains %q", c.in, out, c.mustNot)
		}
	}
	for _, keep := range []string{"Reading package lists... Done", "installing /home/synus/.synus/versions/1.2.3/bin", "SYNUS ok"} {
		if got := r.Line(keep); got != keep {
			t.Errorf("Line(%q) = %q; ordinary text must pass through", keep, got)
		}
	}
	if got := r.Line(strings.Repeat("x ", 400)); len([]rune(got)) > maxLogLine+3 {
		t.Errorf("line not bounded: %d", len(got))
	}
}

// ---- provisioner over an in-process SSH server ----

type recorder struct {
	mu       sync.Mutex
	events   []string // "phase|line"
	statuses []string
	reports  []contracts.InstallReport
}

func (r *recorder) report(_ context.Context, _, _ string, rep contracts.InstallReport) {
	r.mu.Lock()
	r.reports = append(r.reports, rep)
	r.mu.Unlock()
}

func (r *recorder) lastReport() (contracts.InstallReport, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reports) == 0 {
		return contracts.InstallReport{}, false
	}
	return r.reports[len(r.reports)-1], true
}

func (r *recorder) emit(_, _, phase, line string) {
	r.mu.Lock()
	r.events = append(r.events, phase+"|"+line)
	r.mu.Unlock()
}

func (r *recorder) setStatus(_ context.Context, _, _, s string) error {
	r.mu.Lock()
	r.statuses = append(r.statuses, s)
	r.mu.Unlock()
	return nil
}

func (r *recorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.events, "\n")
}

func (r *recorder) hasStatus(s string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.statuses {
		if x == s {
			return true
		}
	}
	return false
}

// chanQueue runs the job in a goroutine and reports its result.
type chanQueue struct{ done chan error }

func (q *chanQueue) Enqueue(j Job) error {
	go func() { q.done <- j.Run(context.Background()) }()
	return nil
}

const testScript = "#!/bin/bash\necho installing\n"
const testToken = "snj_TESTTOKENvalue1234567890"

type rig struct {
	p   *Provisioner
	rec *recorder
	q   *chanQueue
}

func newRig(t *testing.T, cfg Config) *rig {
	t.Helper()
	return newRigHooks(t, cfg, nil)
}

// newRigHooks is newRig with a chance to change the hooks (mod may be nil).
func newRigHooks(t *testing.T, cfg Config, mod func(*Hooks)) *rig {
	t.Helper()
	cfg.AllowPrivate = true
	cfg.PublicURL = "https://hub.example.com"
	if cfg.DialTimeout == 0 {
		cfg.DialTimeout = 5 * time.Second
	}
	rec := &recorder{}
	q := &chanQueue{done: make(chan error, 1)}
	h := Hooks{
		Emit:           rec.emit,
		SetStatus:      rec.setStatus,
		IssueJoinToken: func(context.Context, string, string) (string, error) { return testToken, nil },
		Script:         func() ([]byte, error) { return []byte(testScript), nil },
		Report:         rec.report,
	}
	if mod != nil {
		mod(&h)
	}
	p := New(cfg, h, q)
	t.Cleanup(p.Close)
	return &rig{p: p, rec: rec, q: q}
}

func (r *rig) waitJob(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.q.done:
		return err
	case <-time.After(120 * time.Second):
		t.Fatal("install job did not finish")
		return nil
	}
}

func zeroed(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// installOutput is what the fake installer prints.
func installHandler(isRoot, sudoNeedsPassword bool, extra string) execHandler {
	return fakeHost{root: isRoot, sudoNeedsPassword: sudoNeedsPassword, extra: extra}.handler()
}

// fakeHost scripts the fake server's answers.
type fakeHost struct {
	root              bool
	sudoNeedsPassword bool
	sudoPassword      string // accepted by `sudo -S -v` (and the install)
	extra             string // an extra installer output line
	motd              string // printed before every command's output (shell rc noise)
	installExit       int
	installOut        []string // replaces the default installer output when set
	diagOut           []string // output of the diagnostics command
}

func (f fakeHost) handler() execHandler {
	return func(cmd string, stdin []byte, out, errw io.Writer) int {
		if f.motd != "" {
			fmt.Fprintln(out, f.motd)
		}
		isRoot, sudoNeedsPassword, extra := f.root, f.sudoNeedsPassword, f.extra
		switch {
		case cmd == uidCmd:
			if isRoot {
				fmt.Fprintln(out, "SYNUS_UID=0")
			} else {
				fmt.Fprintln(out, "SYNUS_UID=1000")
			}
			return 0
		case cmd == sudoCheckCmd:
			if sudoNeedsPassword {
				fmt.Fprintln(errw, "sudo: a password is required")
				return 1
			}
			return 0
		case cmd == sudoVerifyCmd:
			if string(stdin) == f.sudoPassword+"\n" {
				return 0
			}
			fmt.Fprintln(errw, "sudo: 1 incorrect password attempt")
			return 1
		case strings.Contains(cmd, "journalctl"):
			for _, l := range f.diagOut {
				fmt.Fprintln(out, l)
			}
			return 0
		case f.installOut != nil:
			for _, l := range f.installOut {
				fmt.Fprintln(errw, l)
			}
			return f.installExit
		default:
			fmt.Fprintln(out, "[synus-install] SYNUS_PHASE installing_deps")
			fmt.Fprintln(out, "[synus-install] installing system packages")
			fmt.Fprintln(errw, "debconf: unable to initialize frontend")
			if extra != "" {
				fmt.Fprintln(out, extra)
			}
			fmt.Fprintln(out, "[synus-install] SYNUS_PHASE installing_agent")
			return 0
		}
	}
}

func TestProbeCapturesFingerprintWithoutAuthenticating(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse", installHandler(true, false, ""))
	r := newRig(t, Config{})
	pw := []byte("pw-correct-horse")
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{Host: "127.0.0.1", Port: srv.port, Username: "root"}, Credentials{Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	if want := ssh.FingerprintSHA256(srv.hostKey.PublicKey()); fp != want {
		t.Fatalf("fingerprint %q, want %q", fp, want)
	}
	if srv.authAttempts.Load() != 0 {
		t.Fatalf("probe authenticated (%d attempts): credentials were exposed to an unverified host", srv.authAttempts.Load())
	}
	if r.p.PendingCount() != 1 {
		t.Fatalf("pending = %d", r.p.PendingCount())
	}
}

func TestProbeRejectsBadInput(t *testing.T) {
	srv := startSSH(t, "root", "x", installHandler(true, false, ""))
	r := newRig(t, Config{})
	for name, tc := range map[string]struct {
		t Target
		c Credentials
	}{
		"shell metachar user": {Target{"127.0.0.1", srv.port, "root; reboot"}, Credentials{Password: []byte("x")}},
		"empty user":          {Target{"127.0.0.1", srv.port, ""}, Credentials{Password: []byte("x")}},
		"no credentials":      {Target{"127.0.0.1", srv.port, "root"}, Credentials{}},
		"garbage key":         {Target{"127.0.0.1", srv.port, "root"}, Credentials{PrivateKey: []byte("not a key")}},
	} {
		if _, err := r.p.Probe(context.Background(), "u1", "n", tc.t, tc.c); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("%s: err = %v, want ErrBadCredentials", name, err)
		}
	}
	// Unreachable port.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if _, err := r.p.Probe(context.Background(), "u1", "n", Target{"127.0.0.1", port, "root"}, Credentials{Password: []byte("x")}); !errors.Is(err, ErrUnreachable) {
		t.Errorf("closed port: err = %v", err)
	}
	// Not an SSH server.
	bad, _ := net.Listen("tcp", "127.0.0.1:0")
	defer bad.Close()
	go func() {
		c, err := bad.Accept()
		if err == nil {
			c.Write([]byte("HTTP/1.1 400 nope\r\n\r\n"))
			c.Close()
		}
	}()
	if _, err := r.p.Probe(context.Background(), "u1", "n", Target{"127.0.0.1", bad.Addr().(*net.TCPAddr).Port, "root"}, Credentials{Password: []byte("x")}); !errors.Is(err, ErrUnreachable) {
		t.Errorf("non-ssh: err = %v", err)
	}
	if r.p.PendingCount() != 0 {
		t.Errorf("failed probes left %d pending", r.p.PendingCount())
	}
}

func TestProbeDeniesPrivateWhenNotAllowed(t *testing.T) {
	srv := startSSH(t, "root", "x", installHandler(true, false, ""))
	r := newRig(t, Config{})
	r.p.policy.AllowPrivate = false
	r.p.cfg.AllowPrivate = false
	if _, err := r.p.Probe(context.Background(), "u1", "n", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: []byte("x")}); !errors.Is(err, ErrHostDenied) {
		t.Fatalf("err = %v, want ErrHostDenied", err)
	}
	if srv.handshakes.Load() != 0 {
		t.Fatal("hub connected to a denied host")
	}
}

func TestConfirmFingerprintMismatch(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse", installHandler(true, false, ""))
	r := newRig(t, Config{})
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: []byte("pw-correct-horse")})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); !errors.Is(err, ErrFingerprintMismatch) {
		t.Fatalf("err = %v", err)
	}
	if err := r.p.Confirm(context.Background(), "other-user", "n1", fp); !errors.Is(err, ErrNoPending) {
		t.Fatalf("other user confirm: err = %v", err)
	}
	if r.p.PendingCount() != 1 {
		t.Fatal("a rejected confirm must keep the pending connection")
	}
}

func TestInstallAsRootPassword(t *testing.T) {
	const pw = "pw-correct-horse-42"
	srv := startSSH(t, "root", pw, installHandler(true, false,
		"leak test: password="+pw+" and token "+testToken+" and Bearer abcdef123456"))
	r := newRig(t, Config{})
	pwb := []byte(pw)
	creds := Credentials{Password: pwb}
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, creds)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); err != nil {
		t.Fatal(err)
	}
	if err := r.waitJob(t); err != nil {
		t.Fatalf("job: %v\nevents:\n%s", err, r.rec.all())
	}

	cmds := srv.commands()
	if len(cmds) != 2 || cmds[0] != uidCmd {
		t.Fatalf("commands = %q", cmds)
	}
	wantCmd := "exec bash -s -- --hub 'https://hub.example.com'"
	if cmds[1] != wantCmd {
		t.Fatalf("install command = %q\nwant %q", cmds[1], wantCmd)
	}
	assertTokenNotInArgv(t, cmds[1], testToken)
	if string(srv.stdinOf(1)) != tokenPrefix+testScript {
		t.Fatalf("script not streamed over stdin: %q", srv.stdinOf(1))
	}
	ev := r.rec.all()
	for _, secret := range []string{pw, testToken, "abcdef123456"} {
		if strings.Contains(ev, secret) {
			t.Errorf("secret %q leaked into node_status events:\n%s", secret, ev)
		}
	}
	for _, want := range []string{"connecting|", "installing_deps|", "installing_agent|", "starting|"} {
		if !strings.Contains(ev, want) {
			t.Errorf("events lack %q:\n%s", want, ev)
		}
	}
	if strings.Contains(ev, "SYNUS_PHASE") {
		t.Errorf("phase marker lines must become phases, not log lines:\n%s", ev)
	}
	if !zeroed(pwb) {
		t.Error("password bytes were not zeroed after the job")
	}
	if r.p.PendingCount() != 0 {
		t.Error("credentials still held after install")
	}
	if !r.rec.hasStatus("installing") {
		t.Errorf("statuses = %v", r.rec.statuses)
	}
}

func TestInstallNonRootSudoPasswordViaStdin(t *testing.T) {
	const pw = "pw-correct-horse-42"
	srv := startSSH(t, "deploy", pw, fakeHost{sudoNeedsPassword: true, sudoPassword: pw}.handler())
	r := newRig(t, Config{})
	pwb := []byte(pw)
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "deploy"}, Credentials{Password: pwb})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); err != nil {
		t.Fatal(err)
	}
	if err := r.waitJob(t); err != nil {
		t.Fatalf("job: %v\nevents:\n%s", err, r.rec.all())
	}
	cmds := srv.commands()
	if len(cmds) != 4 || cmds[1] != sudoCheckCmd || cmds[2] != sudoVerifyCmd {
		t.Fatalf("commands = %q", cmds)
	}
	if got := string(srv.stdinOf(2)); got != pw+"\n" {
		t.Fatalf("sudo -v stdin = %q; want only the password line", got)
	}
	if !strings.HasPrefix(cmds[3], "exec sudo -S -p '' -k bash -s -- --hub ") {
		t.Fatalf("sudo command = %q", cmds[3])
	}
	assertTokenNotInArgv(t, cmds[3], testToken)
	for i, c := range cmds {
		if strings.Contains(c, pw) {
			t.Errorf("password found in argv of command %d: %q", i, c)
		}
	}
	if got := string(srv.stdinOf(3)); got != pw+"\n"+tokenPrefix+testScript {
		t.Fatalf("stdin = %q; want password line then script", got)
	}
	if strings.Contains(r.rec.all(), pw) {
		t.Error("sudo password leaked into events")
	}
	if !zeroed(pwb) {
		t.Error("password not zeroed")
	}
}

func TestInstallNonRootPasswordlessSudoWithKeyAndPassphrase(t *testing.T) {
	srv := startSSH(t, "deploy", "", installHandler(false, false, ""))
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	srv.pubKey = signer.PublicKey()
	pass := []byte("key-passphrase-1")
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", pass)
	if err != nil {
		t.Fatal(err)
	}
	keyBytes := pemEncode(blk)
	r := newRig(t, Config{})

	// Without the passphrase the key is refused up front.
	if _, err := r.p.Probe(context.Background(), "u1", "n0", Target{"127.0.0.1", srv.port, "deploy"},
		Credentials{PrivateKey: append([]byte(nil), keyBytes...)}); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("missing passphrase: err = %v", err)
	}
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "deploy"},
		Credentials{PrivateKey: keyBytes, Passphrase: pass})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); err != nil {
		t.Fatal(err)
	}
	if err := r.waitJob(t); err != nil {
		t.Fatalf("job: %v\nevents:\n%s", err, r.rec.all())
	}
	cmds := srv.commands()
	if len(cmds) != 3 || !strings.HasPrefix(cmds[2], "exec sudo -n bash -s -- --hub ") {
		t.Fatalf("commands = %q", cmds)
	}
	assertTokenNotInArgv(t, cmds[2], testToken)
	if string(srv.stdinOf(2)) != tokenPrefix+testScript {
		t.Fatalf("stdin = %q (no password line expected with passwordless sudo)", srv.stdinOf(2))
	}
	if !zeroed(keyBytes) || !zeroed(pass) {
		t.Error("key material not zeroed")
	}
}

func TestInstallNonRootNoSudoPasswordFails(t *testing.T) {
	srv := startSSH(t, "deploy", "", installHandler(false, true, ""))
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	srv.pubKey = signer.PublicKey()
	blk, _ := ssh.MarshalPrivateKey(priv, "")
	key := pemEncode(blk)
	r := newRig(t, Config{})
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "deploy"}, Credentials{PrivateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); err != nil {
		t.Fatal(err)
	}
	if err := r.waitJob(t); err == nil {
		t.Fatal("job should fail: sudo needs a password and none was given")
	}
	if !r.rec.hasStatus("error") || !strings.Contains(r.rec.all(), "needs a password for sudo") {
		t.Errorf("expected an error status and explanation; statuses=%v events=\n%s", r.rec.statuses, r.rec.all())
	}
	if len(srv.commands()) != 2 {
		t.Errorf("no install command may run without sudo: %q", srv.commands())
	}
}

func TestHostKeyPinMismatchRejectedAndCredentialsWiped(t *testing.T) {
	const pw = "pw-correct-horse-42"
	srv := startSSH(t, "root", pw, installHandler(true, false, ""))
	r := newRig(t, Config{})
	pwb := []byte(pw)
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: pwb})
	if err != nil {
		t.Fatal(err)
	}
	authBefore := srv.authAttempts.Load()

	// A man in the middle (or a re-imaged server) presents a different host key
	// between the probe and the install.
	srv.setHostKey(newSigner(t))

	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); err != nil {
		t.Fatal(err)
	}
	if err := r.waitJob(t); err == nil {
		t.Fatal("install must fail when the host key no longer matches the pinned one")
	}
	if got := srv.authAttempts.Load(); got != authBefore {
		t.Fatalf("credentials were offered to a host with a different key (%d auth attempts)", got-authBefore)
	}
	if len(srv.commands()) != 0 {
		t.Fatalf("commands ran against an unpinned host: %q", srv.commands())
	}
	if !r.rec.hasStatus("error") {
		t.Errorf("statuses = %v", r.rec.statuses)
	}
	if !zeroed(pwb) {
		t.Error("password not zeroed after the failed install")
	}
	if r.p.PendingCount() != 0 {
		t.Error("credentials still held")
	}
	if strings.Contains(r.rec.all(), pw) {
		t.Error("password leaked into events")
	}
}

func TestWrongPasswordFailsCleanly(t *testing.T) {
	srv := startSSH(t, "root", "the-real-password", installHandler(true, false, ""))
	r := newRig(t, Config{})
	wrong := []byte("a-wrong-password")
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: wrong})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); err != nil {
		t.Fatal(err)
	}
	if err := r.waitJob(t); err == nil {
		t.Fatal("expected failure")
	}
	if !r.rec.hasStatus("error") || !zeroed(wrong) {
		t.Errorf("statuses=%v zeroed=%v", r.rec.statuses, zeroed(wrong))
	}
	if strings.Contains(r.rec.all(), "a-wrong-password") {
		t.Error("password leaked")
	}
}

func TestCredentialsExpire(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse", installHandler(true, false, ""))
	r := newRig(t, Config{CredTTL: 80 * time.Millisecond})
	pwb := []byte("pw-correct-horse")
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: pwb})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for r.p.PendingCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if r.p.PendingCount() != 0 {
		t.Fatal("credentials outlived their TTL")
	}
	if !zeroed(pwb) {
		t.Error("expired credentials not zeroed")
	}
	if !r.rec.hasStatus("error") {
		t.Errorf("statuses = %v", r.rec.statuses)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); !errors.Is(err, ErrNoPending) {
		t.Fatalf("confirm after expiry: %v", err)
	}
}

func TestDiscardWipes(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse", installHandler(true, false, ""))
	r := newRig(t, Config{})
	pwb := []byte("pw-correct-horse")
	if _, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: pwb}); err != nil {
		t.Fatal(err)
	}
	r.p.Discard("n1")
	if r.p.PendingCount() != 0 || !zeroed(pwb) {
		t.Fatal("Discard must drop and zero credentials")
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"abc":       `'abc'`,
		"a b":       `'a b'`,
		"it's":      `'it'\''s'`,
		"$(reboot)": `'$(reboot)'`,
		"a;b":       `'a;b'`,
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
	if argSafe.MatchString("x'; reboot; '") || argSafe.MatchString("a b") || argSafe.MatchString("$(x)") {
		t.Error("argSafe accepts shell metacharacters")
	}
	if !argSafe.MatchString(testToken) || !argSafe.MatchString("https://hub.example.com:8642/base") {
		t.Error("argSafe rejects a legitimate token/URL")
	}
}

func TestGoQueueBounds(t *testing.T) {
	q := NewGoQueue(1, time.Second)
	defer q.Close()
	block := make(chan struct{})
	if err := q.Enqueue(jobFunc(func(ctx context.Context) error { <-block; return nil })); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(jobFunc(func(ctx context.Context) error { return nil })); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
	close(block)
}

type jobFunc func(ctx context.Context) error

func (f jobFunc) Name() string                  { return "test" }
func (f jobFunc) Run(ctx context.Context) error { return f(ctx) }

var _ = bytes.MinRead

// tokenPrefix is the first stdin line of an install: the join token is exported
// there and never appears in a remote argv.
var tokenPrefix = "export SYNUS_JOIN_TOKEN='" + testToken + "'\n"

// assertTokenNotInArgv checks that the remote command line carries no join token.
func assertTokenNotInArgv(t *testing.T, cmd, token string) {
	t.Helper()
	if strings.Contains(cmd, "SYNUS_JOIN_TOKEN") || (token != "" && strings.Contains(cmd, token)) {
		t.Fatalf("join token visible in argv: %q", cmd)
	}
}

func TestRedactorBytesWipe(t *testing.T) {
	secret := []byte("line-one-secret\nline-two-secret")
	r := &Redactor{}
	r.AddBytes(secret)
	for i := range secret { // the caller zeroes its original; the redactor must still match
		secret[i] = 0
	}
	if out := r.Line("a line-two-secret b"); strings.Contains(out, "line-two-secret") {
		t.Fatalf("not redacted: %q", out)
	}
	held := r.literals
	r.Wipe()
	for _, l := range held {
		if !zeroed(l) {
			t.Fatal("redactor literal not zeroed by Wipe")
		}
	}
	if r.literals != nil {
		t.Fatal("literals kept after Wipe")
	}
}

func TestDoubleConfirmDoesNotDisturbRunningInstall(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse-42", installHandler(true, false, ""))
	r := newRig(t, Config{})
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: []byte("pw-correct-horse-42")})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); err != nil {
		t.Fatal(err)
	}
	// The job is queued/running; its pending entry is gone but running is set.
	if err := r.p.Confirm(context.Background(), "u1", "n1", fp); !errors.Is(err, ErrAlreadyConfirmed) && !errors.Is(err, ErrNoPending) {
		t.Fatalf("second confirm err = %v", err)
	}
	if err := r.waitJob(t); err != nil {
		t.Fatalf("job: %v", err)
	}
}
