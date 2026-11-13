package provision

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/synus/hub/internal/contracts"
)

func installErr(t *testing.T, err error, wantCode string) *InstallError {
	t.Helper()
	var ie *InstallError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %v (%T), want *InstallError %s", err, err, wantCode)
	}
	if ie.Code != wantCode {
		t.Fatalf("code = %q (%s), want %q", ie.Code, ie.Message, wantCode)
	}
	return ie
}

func keyPair(t *testing.T) (ssh.PublicKey, []byte) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return signer.PublicKey(), pemEncode(blk)
}

func probeConfirm(t *testing.T, r *rig, srv *testSSH, user string, c Credentials, opts contracts.InstallOpts) error {
	t.Helper()
	fp, err := r.p.Probe(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, user}, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.ConfirmWithOptions(context.Background(), "u1", "n1", fp, opts); err != nil {
		t.Fatal(err)
	}
	return r.waitJob(t)
}

func TestWrongSudoPasswordFailsBeforeTheScript(t *testing.T) {
	const loginPW = "login-pw-correct-1"
	srv := startSSH(t, "deploy", loginPW, fakeHost{sudoNeedsPassword: true, sudoPassword: "the-real-sudo-pw"}.handler())
	tokens := 0
	r := newRigHooks(t, Config{}, func(h *Hooks) {
		h.IssueJoinToken = func(context.Context, string, string) (string, error) { tokens++; return testToken, nil }
	})
	sudo := []byte("a-wrong-sudo-pw")
	err := probeConfirm(t, r, srv, "deploy", Credentials{Password: []byte(loginPW), SudoPassword: sudo}, contracts.InstallOpts{})
	ie := installErr(t, err, CodeSudoRejected)
	if !strings.Contains(ie.Message, "sudo did not accept the password") {
		t.Errorf("message = %q", ie.Message)
	}
	cmds := srv.commands()
	if len(cmds) != 3 || cmds[2] != sudoVerifyCmd {
		t.Fatalf("commands = %q; the installer must not start after a rejected sudo password", cmds)
	}
	if got := string(srv.stdinOf(2)); got != "a-wrong-sudo-pw\n" {
		t.Fatalf("sudo -v stdin = %q; want only the password line", got)
	}
	for i := range cmds {
		if strings.Contains(string(srv.stdinOf(i)), testToken) || strings.Contains(string(srv.stdinOf(i)), "SYNUS_JOIN_TOKEN") {
			t.Fatalf("join token written to the stdin of %q", cmds[i])
		}
	}
	if tokens != 0 {
		t.Errorf("a join token was issued (%d) before sudo was verified", tokens)
	}
	rep, ok := r.rec.lastReport()
	if !ok || !rep.Failed || !strings.HasPrefix(rep.Error, CodeSudoRejected+": ") {
		t.Errorf("report = %+v", rep)
	}
	if strings.Contains(r.rec.all()+rep.LogTail, "a-wrong-sudo-pw") {
		t.Error("sudo password leaked")
	}
	if !zeroed(sudo) {
		t.Error("sudo password not zeroed")
	}
}

func TestKeyLoginWithSudoPassword(t *testing.T) {
	const sudoPW = "sudo-pw-for-key-user"
	srv := startSSH(t, "deploy", "", fakeHost{sudoNeedsPassword: true, sudoPassword: sudoPW}.handler())
	pub, key := keyPair(t)
	srv.pubKey = pub
	r := newRig(t, Config{})
	sp := []byte(sudoPW)
	if err := probeConfirm(t, r, srv, "deploy", Credentials{PrivateKey: key, SudoPassword: sp}, contracts.InstallOpts{}); err != nil {
		t.Fatalf("job: %v\n%s", err, r.rec.all())
	}
	cmds := srv.commands()
	if len(cmds) != 4 || !strings.HasPrefix(cmds[3], "exec sudo -S -p '' -k bash -s -- --hub ") {
		t.Fatalf("commands = %q", cmds)
	}
	if got := string(srv.stdinOf(3)); got != sudoPW+"\n"+tokenPrefix+testScript {
		t.Fatalf("install stdin = %q", got)
	}
	for _, c := range cmds {
		if strings.Contains(c, sudoPW) {
			t.Fatalf("sudo password in argv: %q", c)
		}
	}
	if strings.Contains(r.rec.all(), sudoPW) {
		t.Error("sudo password leaked into events")
	}
	if !zeroed(sp) || !zeroed(key) {
		t.Error("credentials not zeroed")
	}
}

func TestMOTDNoiseDoesNotBreakUIDParse(t *testing.T) {
	// A shell rc that prints a banner, including a bare number, on every command.
	srv := startSSH(t, "root", "pw-correct-horse-42", fakeHost{root: true, motd: "Welcome to Ubuntu 24.04 LTS\n0\n1000 updates can be applied"}.handler())
	r := newRig(t, Config{})
	if err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte("pw-correct-horse-42")}, contracts.InstallOpts{}); err != nil {
		t.Fatalf("job: %v\n%s", err, r.rec.all())
	}
	cmds := srv.commands()
	if len(cmds) != 2 || cmds[1] != "exec bash -s -- --hub 'https://hub.example.com'" {
		t.Fatalf("commands = %q (root must be detected through the marker)", cmds)
	}

	// Noise only, no marker: fail clearly instead of guessing.
	srv2 := startSSH(t, "root", "pw-correct-horse-42", func(cmd string, _ []byte, out, _ io.Writer) int {
		io.WriteString(out, "0\n")
		return 0
	})
	r2 := newRig(t, Config{})
	err := probeConfirm(t, r2, srv2, "root", Credentials{Password: []byte("pw-correct-horse-42")}, contracts.InstallOpts{})
	installErr(t, err, CodeSessionFailed)
	if len(srv2.commands()) != 1 {
		t.Fatalf("commands = %q", srv2.commands())
	}
}

func TestKeyboardInteractiveOTPRefused(t *testing.T) {
	const pw = "pw-correct-horse-42"
	for name, qs := range map[string][]string{
		"otp":         {"Verification code: "},
		"two prompts": {"Password: ", "Verification code: "},
	} {
		t.Run(name, func(t *testing.T) {
			srv := startSSH(t, "root", pw, installHandler(true, false, ""))
			srv.kbdQuestions = qs
			r := newRig(t, Config{})
			err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte(pw)}, contracts.InstallOpts{})
			ie := installErr(t, err, CodeMFAUnsupported)
			if !strings.Contains(ie.Message, "two-factor") {
				t.Errorf("message = %q", ie.Message)
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			for _, a := range srv.kbdAnswers {
				for _, s := range a {
					if s == pw {
						t.Fatal("the password was sent to a non-password prompt")
					}
				}
			}
			if len(srv.cmds) != 0 {
				t.Fatalf("commands ran: %q", srv.cmds)
			}
		})
	}
}

func TestKeyboardInteractivePasswordPromptAccepted(t *testing.T) {
	const pw = "pw-correct-horse-42"
	srv := startSSH(t, "root", pw, installHandler(true, false, ""))
	srv.kbdQuestions = []string{"Password: "}
	r := newRig(t, Config{})
	if err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte(pw)}, contracts.InstallOpts{}); err != nil {
		t.Fatalf("job: %v\n%s", err, r.rec.all())
	}
}

func TestKeepAliveRequestsAreSent(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse-42", func(cmd string, _ []byte, out, _ io.Writer) int {
		if cmd == uidCmd {
			io.WriteString(out, "SYNUS_UID=0\n")
			return 0
		}
		time.Sleep(400 * time.Millisecond) // a slow installer step
		return 0
	})
	r := newRig(t, Config{KeepAlive: 40 * time.Millisecond})
	if err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte("pw-correct-horse-42")}, contracts.InstallOpts{}); err != nil {
		t.Fatalf("job: %v", err)
	}
	if n := srv.keepalives.Load(); n < 3 {
		t.Fatalf("keepalives = %d, want several during a silent install step", n)
	}
}

func TestErrorLinesForwardedAndTailReported(t *testing.T) {
	const pw = "pw-correct-horse-42"
	out := []string{
		"[synus-install] SYNUS_PHASE installing_deps",
		"Reading package lists...",
		"[synus-install] still working: apt-get install (30s)",
		"[synus-install] WARNING: ripgrep needs the universe repository",
		"secret line password=" + pw + " token " + testToken,
		"E: Could not get lock /var/lib/dpkg/lock-frontend",
		"[synus-install] ERROR: apt-get failed (dpkg lock held)",
		"[synus-install] SYNUS_ERROR apt_failed apt-get failed (dpkg lock held)",
	}
	for i := 0; i < 250; i++ { // more than the tail keeps
		out = append([]string{"filler line"}, out...)
	}
	srv := startSSH(t, "root", pw, fakeHost{root: true, installOut: out, installExit: 1}.handler())
	r := newRig(t, Config{})
	err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte(pw)}, contracts.InstallOpts{})
	ie := installErr(t, err, "apt_failed")
	if ie.Message != "apt-get failed (dpkg lock held)" {
		t.Errorf("message = %q", ie.Message)
	}
	ev := r.rec.all()
	for _, want := range []string{"|WARNING: ripgrep needs the universe repository", "|still working: apt-get install (30s)", "|ERROR: apt-get failed (dpkg lock held)"} {
		if !strings.Contains(ev, want) {
			t.Errorf("events lack %q:\n%s", want, ev)
		}
	}
	if strings.Count(ev, "ERROR: apt-get failed") != 1 {
		t.Errorf("the error line must be forwarded once:\n%s", ev)
	}
	if strings.Contains(ev, "Reading package lists") || strings.Contains(ev, "Could not get lock") {
		t.Errorf("ordinary output must not be forwarded live:\n%s", ev)
	}
	rep, ok := r.rec.lastReport()
	if !ok || !rep.Failed || rep.Error != "apt_failed: apt-get failed (dpkg lock held)" || rep.Phase != "installing_deps" {
		t.Fatalf("report = %+v", rep)
	}
	lines := strings.Split(rep.LogTail, "\n")
	if len(lines) > tailLines {
		t.Errorf("tail has %d lines, want <= %d", len(lines), tailLines)
	}
	if !strings.Contains(rep.LogTail, "Could not get lock") || !strings.Contains(rep.LogTail, "SYNUS_ERROR apt_failed") {
		t.Errorf("tail lacks the failure context:\n%s", rep.LogTail)
	}
	for _, secret := range []string{pw, testToken} {
		if strings.Contains(rep.LogTail, secret) || strings.Contains(ev, secret) {
			t.Errorf("secret %q in the tail or events", secret)
		}
	}
}

func TestOnlineTimeoutRunsLinkDiagnostics(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse-42", fakeHost{root: true,
		diagOut: []string{"failed", "inactive", "synus-link: dial hub: x509: certificate signed by unknown authority"}}.handler())
	r := newRigHooks(t, Config{WaitOnline: 150 * time.Millisecond, PollOnlineEach: 20 * time.Millisecond}, func(h *Hooks) {
		h.NodeOnline = func(context.Context, string, string) bool { return false }
	})
	err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte("pw-correct-horse-42")}, contracts.InstallOpts{})
	installErr(t, err, CodeLinkNotConnected)
	cmds := srv.commands()
	if len(cmds) != 3 || !strings.Contains(cmds[2], "systemctl is-active synus-link") || !strings.Contains(cmds[2], "journalctl -u synus-link") {
		t.Fatalf("commands = %q", cmds)
	}
	if !strings.Contains(r.rec.all(), "|synus-link: dial hub: x509") {
		t.Errorf("diagnostics not forwarded:\n%s", r.rec.all())
	}
	if rep, _ := r.rec.lastReport(); !strings.Contains(rep.LogTail, "certificate signed by unknown authority") {
		t.Errorf("diagnostics not in the tail: %q", rep.LogTail)
	}
}

func TestAgentMissingExitIsReportedButNotFatal(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse-42", fakeHost{root: true, installExit: 3, installOut: []string{
		"[synus-install] WARNING: the agent did not install; the link is running so the app can retry",
		"[synus-install] SYNUS_ERROR agent_missing the agent did not install",
	}}.handler())
	r := newRigHooks(t, Config{}, func(h *Hooks) {
		h.NodeOnline = func(context.Context, string, string) bool { return true }
	})
	if err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte("pw-correct-horse-42")}, contracts.InstallOpts{}); err != nil {
		t.Fatalf("job: %v", err)
	}
	rep, ok := r.rec.lastReport()
	if !ok || rep.Failed || rep.Error != "agent_missing: the agent did not install" {
		t.Fatalf("report = %+v", rep)
	}
	if r.rec.hasStatus("error") {
		t.Error("status must not become error when the link is online")
	}
}

func TestInstallOptionsBecomeFixedFlags(t *testing.T) {
	srv := startSSH(t, "root", "pw-correct-horse-42", installHandler(true, false, ""))
	r := newRig(t, Config{})
	opts := contracts.InstallOpts{AllowApt: true, WithDocker: true, WithBrowser: true, NoSwap: true}
	if err := probeConfirm(t, r, srv, "root", Credentials{Password: []byte("pw-correct-horse-42")}, opts); err != nil {
		t.Fatal(err)
	}
	want := "exec bash -s -- --hub 'https://hub.example.com' --with-docker --with-browser --no-swap"
	if got := srv.commands()[1]; got != want {
		t.Fatalf("command = %q\nwant %q", got, want)
	}
	if installFlags(contracts.InstallOpts{}, false) != "" {
		t.Error("default options must add no flags")
	}
}

func TestProbeHostReturnsKeyType(t *testing.T) {
	srv := startSSH(t, "root", "x-password", installHandler(true, false, ""))
	r := newRig(t, Config{})
	hk, err := r.p.ProbeHost(context.Background(), "u1", "n1", Target{"127.0.0.1", srv.port, "root"}, Credentials{Password: []byte("x-password")})
	if err != nil {
		t.Fatal(err)
	}
	if hk.Type != ssh.KeyAlgoED25519 || hk.KeygenCommand != "ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub" {
		t.Fatalf("host key = %+v", hk)
	}
	if got, ok := r.p.PendingHostKey("n1"); !ok || got != hk {
		t.Fatalf("PendingHostKey = %+v, %v", got, ok)
	}
	for typ, want := range map[string]string{"ecdsa-sha2-nistp256": "ecdsa", "ssh-rsa": "rsa"} {
		if c := keygenCommand(typ); !strings.Contains(c, "ssh_host_"+want+"_key.pub") {
			t.Errorf("keygenCommand(%s) = %q", typ, c)
		}
	}
}

func TestRepairUsesPinnedKey(t *testing.T) {
	const pw = "pw-correct-horse-42"
	srv := startSSH(t, "root", pw, installHandler(true, false, ""))
	pinned := ssh.FingerprintSHA256(srv.hostKey.PublicKey())
	r := newRig(t, Config{})
	tgt := Target{"127.0.0.1", srv.port, "root"}

	if err := r.p.Repair(context.Background(), "u1", "n1", tgt, "", Credentials{Password: []byte(pw)}, RepairOptions{}); !errors.Is(err, ErrNoPinnedKey) {
		t.Fatalf("no pin: err = %v", err)
	}
	pwb := []byte(pw)
	if err := r.p.Repair(context.Background(), "u1", "n1", tgt, pinned, Credentials{Password: pwb},
		RepairOptions{Reregister: true, Install: contracts.InstallOpts{WithBrowser: true}}); err != nil {
		t.Fatal(err)
	}
	if err := r.waitJob(t); err != nil {
		t.Fatalf("repair: %v\n%s", err, r.rec.all())
	}
	if srv.handshakes.Load() != 1 {
		t.Errorf("repair must not probe again (handshakes = %d)", srv.handshakes.Load())
	}
	if got := srv.commands()[1]; got != "exec bash -s -- --hub 'https://hub.example.com' --with-browser --reregister" {
		t.Fatalf("command = %q", got)
	}
	if !zeroed(pwb) || !r.rec.hasStatus("installing") {
		t.Error("credentials not zeroed or status not set")
	}

	// The server's key changed since it was pinned: nothing is sent.
	srv.setHostKey(newSigner(t))
	before := srv.authAttempts.Load()
	if err := r.p.Repair(context.Background(), "u1", "n1", tgt, pinned, Credentials{Password: []byte(pw)}, RepairOptions{}); err != nil {
		t.Fatal(err)
	}
	installErr(t, r.waitJob(t), CodeHostKeyChanged)
	if srv.authAttempts.Load() != before {
		t.Fatal("credentials offered to a host whose key changed")
	}
}

func TestRingKeepsLastLines(t *testing.T) {
	rg := newRing(3)
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		rg.add(s)
	}
	if got := rg.String(); got != "c\nd\ne" {
		t.Fatalf("ring = %q", got)
	}
	if got := newRing(3).String(); got != "" {
		t.Fatalf("empty ring = %q", got)
	}
}
