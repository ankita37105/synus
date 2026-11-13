package httpapi

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/wire"
)

func TestJoinCommandRootAndSudo(t *testing.T) {
	cmd := joinCommand("https://hub.example.test", "snj_abc", contracts.InstallOpts{AllowApt: true, WithBrowser: true}, false)
	for _, want := range []string{
		`$( [ "$(id -u)" = 0 ] || echo "sudo --preserve-env=SYNUS_JOIN_TOKEN" )`,
		"SYNUS_JOIN_TOKEN=snj_abc ", "bash -s -- --hub https://hub.example.test --with-browser",
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("command %q lacks %q", cmd, want)
		}
	}
	if strings.Contains(cmd, "--with-docker") || strings.Contains(cmd, "--reregister") {
		t.Errorf("unrequested flags in %q", cmd)
	}
	if !strings.HasSuffix(joinCommand("https://h", "snj_x", contracts.InstallOpts{NoSwap: true}, true), "--no-swap --reregister") {
		t.Error("no-swap/reregister flags missing")
	}
	// Expand the command word for real (when a POSIX shell is around): as root the
	// sub-shell adds nothing, otherwise it adds sudo.
	if sh, err := exec.LookPath("sh"); err == nil {
		out, err := exec.Command(sh, "-c", `echo X $( [ "$(id -u)" = 0 ] || echo "sudo --preserve-env=SYNUS_JOIN_TOKEN" ) bash`).Output()
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(string(out))
		if got != "X bash" && got != "X sudo --preserve-env=SYNUS_JOIN_TOKEN bash" {
			t.Fatalf("expansion = %q", got)
		}
	}
}

func TestJoinTokenCarriesIDs(t *testing.T) {
	tok := newJoinToken("0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210")
	if len(tok) > 200 || strings.ContainsAny(tok, ". ") {
		t.Fatalf("token shape: %q", tok)
	}
	u, n, ok := parseJoinToken(tok)
	if !ok || u != "0123456789abcdef0123456789abcdef" || n != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("parse = %q %q %v", u, n, ok)
	}
	for _, bad := range []string{"", "snj_", "snj_zz", "snj_ffff", "snj_0505abc", "snt_0101ab"} {
		if _, _, ok := parseJoinToken(bad); ok {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestMapInstallReport(t *testing.T) {
	red := provision.NewRedactor("secret-join-token-1")
	// Healthy progress.
	r, keep := mapInstallReport(wire.InstallReportData{Phase: "installing_deps", OS: "ubuntu 24.04", Arch: "amd64"}, red)
	if r.Failed || r.Error != "" || keep || r.Phase != "installing_deps" || r.OS != "ubuntu 24.04" {
		t.Fatalf("progress = %+v", r)
	}
	// Failure before done, with redaction.
	r, keep = mapInstallReport(wire.InstallReportData{Phase: "installing_deps", ErrorCode: "apt_locked",
		Error: "apt busy token=abc123", LogTail: "line1\nusing secret-join-token-1 here\n"}, red)
	if !r.Failed || keep || !strings.HasPrefix(r.Error, "apt_locked: apt busy") || strings.Contains(r.Error, "abc123") ||
		strings.Contains(r.LogTail, "secret-join-token-1") {
		t.Fatalf("failure = %+v", r)
	}
	// Error text without a code.
	r, _ = mapInstallReport(wire.InstallReportData{Phase: "connecting", Error: "boom"}, red)
	if !r.Failed || r.Error != "installer_failed: boom" {
		t.Fatalf("no code = %+v", r)
	}
	// done + agent_* code: link is up, record only the error.
	r, keep = mapInstallReport(wire.InstallReportData{Phase: "done", ErrorCode: "agent_missing", Error: "agent did not install"}, red)
	if r.Failed || !keep || r.Error != "agent_missing: agent did not install" {
		t.Fatalf("agent_missing = %+v keep=%v", r, keep)
	}
	// done + other error is not a failed install.
	r, keep = mapInstallReport(wire.InstallReportData{Phase: "done", ErrorCode: "weird"}, red)
	if r.Failed || keep || r.Error != "" {
		t.Fatalf("done+other = %+v", r)
	}
	// Log tail is capped.
	r, _ = mapInstallReport(wire.InstallReportData{Phase: "starting", ErrorCode: "x", LogTail: strings.Repeat("abcdefghij\n", 5000)}, red)
	if len(r.LogTail) > contracts.MaxInstallLogTail {
		t.Fatalf("log tail %d bytes", len(r.LogTail))
	}
}

func TestE2E_InstallReportAndReissue(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("rep@example.com")
	n, join := e.joinNode(tok, "box")
	uid := userIDOf(t, e, tok)

	code, m := e.do("POST", "/api/node/install-report", "", map[string]any{"phase": "connecting"})
	e.expectStatus(401, "unauthorized", code, m, "no token")
	code, m = e.do("POST", "/api/node/install-report", "snj_garbage", map[string]any{"phase": "connecting"})
	e.expectStatus(401, "unauthorized", code, m, "bad token")
	code, m = e.do("POST", "/api/node/install-report", join, map[string]any{"phase": "bogus"})
	e.expectStatus(400, "invalid_phase", code, m, "bad phase")

	// Before registering: the join token authorises a progress report and a failure.
	code, _ = e.doRaw("POST", "/api/node/install-report", join, map[string]any{"phase": "installing_deps", "os": "ubuntu 24.04", "arch": "amd64",
		"link_version": "1.2.3", "install_opts": map[string]any{"allow_apt": true, "swap": "off"}}, nil)
	if code != 204 {
		t.Fatalf("progress report: %d", code)
	}
	code, _ = e.doRaw("POST", "/api/node/install-report", join, map[string]any{"phase": "installing_deps", "error_code": "low_memory",
		"error": "only 400 MB of RAM; bearer " + join, "log_tail": "apt failed\nusing " + join + "\n", "future_field": 1}, nil)
	if code != 204 {
		t.Fatalf("failure report: %d", code)
	}
	node := func() contracts.Node {
		got, err := e.st.GetNode(t.Context(), uid, n.id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := node()
	if got.Status != contracts.NodeStatusError || !strings.HasPrefix(got.InstallError, "low_memory: only 400 MB") ||
		got.InstallPhase != "installing_deps" || got.OS != "ubuntu 24.04" || got.Arch != "amd64" || got.LinkVersion != "1.2.3" {
		t.Fatalf("node after failure = %+v", got)
	}
	if !got.InstallOpts.AllowApt || !got.InstallOpts.NoSwap {
		t.Fatalf("install opts = %+v", got.InstallOpts)
	}
	if strings.Contains(got.InstallError+got.InstallLogTail, join) || !strings.Contains(got.InstallLogTail, "apt failed") {
		t.Fatalf("token leaked or tail lost: %q / %q", got.InstallError, got.InstallLogTail)
	}
	// The node is visible to the panel with the error.
	code, m = e.do("GET", "/api/nodes", tok, nil)
	e.expectStatus(200, "", code, m, "list")
	if v := m["nodes"].([]any)[0].(map[string]any); v["install_error"] == nil || v["install_log_tail"] == nil {
		t.Fatalf("listing = %v", v)
	}

	// Another user cannot re-issue it; the owner can, and the stuck node recovers.
	other := e.user("other@example.com")
	code, m = e.do("POST", "/api/nodes/"+n.id+"/join-token", other, nil)
	e.expectStatus(404, "node_not_found", code, m, "other user")
	code, m = e.do("POST", "/api/nodes/"+n.id+"/join-token", tok, map[string]any{"install_opts": map[string]any{"with_docker": true}})
	e.expectStatus(200, "", code, m, "reissue")
	join2, _ := m["join_token"].(string)
	cmd, _ := m["command"].(string)
	if join2 == "" || join2 == join || !strings.Contains(cmd, "SYNUS_JOIN_TOKEN="+join2) || !strings.Contains(cmd, `$( [ "$(id -u)" = 0 ]`) ||
		!strings.Contains(cmd, "--with-docker") || strings.Contains(cmd, "--reregister") {
		t.Fatalf("reissue = %v", m)
	}
	got = node()
	if got.Status != contracts.NodeStatusInstalling || got.InstallError != "" || !got.InstallOpts.WithDocker {
		t.Fatalf("node after reissue = %+v", got)
	}
	// The old token is dead, the new one registers.
	if code, _ := n.register(join); code != 401 {
		t.Fatalf("old token registered: %d", code)
	}
	n.mustRegister(join2)

	// Node token: done + agent_missing keeps the node out of "error" and records the error.
	code, _ = e.doRaw("POST", "/api/node/install-report", n.token, map[string]any{"phase": "done", "error_code": "agent_missing", "error": "agent did not install", "agent_version": "9.9.9"}, nil)
	if code != 204 {
		t.Fatalf("agent_missing report: %d", code)
	}
	got = node()
	if got.Status == contracts.NodeStatusError || got.InstallError != "agent_missing: agent did not install" || got.AgentVersion != "9.9.9" {
		t.Fatalf("after agent_missing = %+v", got)
	}
	// A registered node's command replaces its registration.
	code, m = e.do("POST", "/api/nodes/"+n.id+"/join-token", tok, nil)
	e.expectStatus(200, "", code, m, "reissue registered")
	if !strings.Contains(m["command"].(string), "--reregister") {
		t.Fatalf("registered node command: %v", m["command"])
	}
	// A clean done clears the error.
	code, _ = e.doRaw("POST", "/api/node/install-report", n.token, map[string]any{"phase": "done"}, nil)
	if code != 204 {
		t.Fatalf("done report: %d", code)
	}
	if got = node(); got.InstallError != "" || got.InstallPhase != "done" {
		t.Fatalf("after done = %+v", got)
	}
	// A used join token no longer authorises reports.
	if code, _ := e.doRaw("POST", "/api/node/install-report", join2, map[string]any{"phase": "done"}, nil); code != 401 {
		t.Fatalf("used join token report: %d", code)
	}
}

func TestE2E_RetryInstallOverSSH(t *testing.T) {
	e := newE2E(t, e2eOpts{allowPrivate: true})
	tok := e.user("retry@example.com")
	attempts := make(chan int, 16)
	count := 0
	srv := startFakeSSH(t, "root", "pw-retry-123", func(cmd string, stdin []byte, out io.Writer) int {
		switch {
		case strings.Contains(cmd, "id -u"):
			fmt.Fprintln(out, "SYNUS_UID=0")
		case strings.Contains(cmd, "bash -s --"):
			count++
			attempts <- count
			{ // every attempt fails, so no job lingers waiting for a link that never connects
				fmt.Fprintln(out, "SYNUS_ERROR apt_locked another apt process is running")
				return 1
			}
		}
		return 0
	})
	body := func(extra map[string]any) map[string]any {
		b := map[string]any{"username": "root", "auth": map[string]any{"type": "password", "password": "pw-retry-123"}}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	code, m := e.do("POST", "/api/nodes", tok, map[string]any{"name": "ssh box", "host": "127.0.0.1", "port": srv.port, "username": "root",
		"auth": map[string]any{"type": "password", "password": "pw-retry-123", "sudo_password": "sudo-pw-456"}})
	e.expectStatus(202, "", code, m, "create")
	if m["host_key_type"] != "ssh-ed25519" || m["keygen_command"] != "ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub" {
		t.Fatalf("host key info = %v %v", m["host_key_type"], m["keygen_command"])
	}
	n := m["node"].(map[string]any)
	id, fp := n["id"].(string), n["host_fingerprint"].(string)
	code, m = e.do("POST", "/api/nodes/"+id+"/confirm-host", tok, map[string]any{"fingerprint": fp, "install_opts": map[string]any{"allow_apt": true}})
	e.expectStatus(202, "", code, m, "confirm")
	uid := userIDOf(t, e, tok)
	t.Cleanup(func() {
		if t.Failed() {
			got, _ := e.st.GetNode(t.Context(), uid, id)
			t.Logf("debug node: status=%s err=%q tail=%q cmds=%q", got.Status, got.InstallError, got.InstallLogTail, srv.commands())
		}
	})
	eventually(t, "first install fails", func() bool {
		got, _ := e.st.GetNode(t.Context(), uid, id)
		return got.Status == contracts.NodeStatusError && strings.HasPrefix(got.InstallError, "apt_locked") && !e.prov.Running(id)
	})
	if got, _ := e.st.GetNode(t.Context(), uid, id); !got.InstallOpts.AllowApt {
		t.Fatalf("stored node = %+v", got)
	}
	if cmds := srv.commands(); strings.Contains(strings.Join(cmds, "\n"), "--allow-apt") {
		t.Fatalf("confirm install_opts must not add the removed --allow-apt flag: %q", cmds)
	}

	code, m = e.do("POST", "/api/nodes/"+id+"/retry-install", tok, body(map[string]any{"auth": map[string]any{"type": "password"}}))
	e.expectStatus(400, "invalid_auth", code, m, "no password")
	code, m = e.do("POST", "/api/nodes/"+id+"/retry-install", "", body(nil))
	e.expectStatus(401, "", code, m, "unauthenticated")
	other := e.user("someone@example.com")
	code, m = e.do("POST", "/api/nodes/"+id+"/retry-install", other, body(nil))
	e.expectStatus(404, "node_not_found", code, m, "other user")

	code, m = e.do("POST", "/api/nodes/"+id+"/retry-install", tok, body(map[string]any{"install_opts": map[string]any{"with_docker": true}}))
	e.expectStatus(202, "", code, m, "retry")
	eventually(t, "retry ran", func() bool { return count >= 2 && len(srv.commands()) >= 4 && !e.prov.Running(id) })
	cmds := srv.commands()
	last := cmds[len(cmds)-1]
	if !strings.Contains(last, "--with-docker") || strings.Contains(last, "--allow-apt") {
		t.Fatalf("retry command = %q", last)
	}
	if got, _ := e.st.GetNode(t.Context(), uid, id); got.InstallOpts != (contracts.InstallOpts{WithDocker: true}) {
		t.Fatalf("opts after retry = %+v", got.InstallOpts)
	}

	// Repair reuses the stored options.
	code, m = e.do("POST", "/api/nodes/"+id+"/repair", tok, body(map[string]any{"install_opts": map[string]any{"allow_apt": true}}))
	e.expectStatus(202, "", code, m, "repair")
	eventually(t, "repair ran", func() bool { return count >= 3 && !e.prov.Running(id) })
	cmds = srv.commands()
	if last = cmds[len(cmds)-1]; !strings.Contains(last, "--with-docker") || strings.Contains(last, "--allow-apt") {
		t.Fatalf("repair command = %q", last)
	}
}

func TestE2E_RetryNeedsPinnedKey(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("pin@example.com")
	n, _ := e.joinNode(tok, "joined")
	req := map[string]any{"username": "root", "auth": map[string]any{"type": "password", "password": "x"}}
	code, m := e.do("POST", "/api/nodes/"+n.id+"/retry-install", tok, req)
	e.expectStatus(409, "no_pinned_key", code, m, "join-token node")
	code, m = e.do("POST", "/api/nodes/"+n.id+"/repair", tok, req)
	e.expectStatus(409, "no_pinned_key", code, m, "join-token node repair")
}

func TestE2E_JoinTokenCommandAndOptions(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("cmd@example.com")
	code, m := e.do("POST", "/api/nodes/join-token", tok, map[string]any{"name": "opt", "install_opts": map[string]any{"allow_apt": true, "no_swap": true}})
	e.expectStatus(201, "", code, m, "join-token")
	cmd := m["command"].(string)
	if !strings.Contains(cmd, `$( [ "$(id -u)" = 0 ] || echo "sudo --preserve-env=SYNUS_JOIN_TOKEN" )`) ||
		strings.Contains(cmd, "--allow-apt") || !strings.Contains(cmd, "--no-swap") {
		t.Fatalf("command = %q", cmd)
	}
	opts := m["node"].(map[string]any)["install_opts"].(map[string]any)
	if opts["allow_apt"] != true || opts["no_swap"] != true {
		t.Fatalf("node install_opts = %v", opts)
	}
}

func TestE2E_UninstallScript(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	code, _ := e.doRaw("GET", "/uninstall.sh", "", nil, nil)
	if code != 503 {
		t.Fatalf("no script: %d", code)
	}
	body := "#!/usr/bin/env bash\n# Synus node uninstall. Hub __SYNUS_HUB_URL__\necho bye\n"
	if err := os.WriteFile(filepath.Join(e.bundleDir, "uninstall.sh"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	code, raw := e.doRaw("GET", "/uninstall.sh", "", nil, nil)
	if code != 200 {
		t.Fatalf("uninstall.sh: %d", code)
	}
	head := strings.Join(strings.SplitN(string(raw), "\n", 4)[:3], "\n")
	if !strings.Contains(head, "Synus node uninstall") || !strings.Contains(string(raw), testPublicURL) {
		t.Fatalf("body = %q", raw)
	}
}

func TestInstallReportRateLimited(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	var last int
	for i := 0; i < bundleMax+5; i++ {
		last, _ = e.doRaw("POST", "/api/node/install-report", "snt_nope", map[string]any{"phase": "connecting"}, nil)
		if last == 429 {
			return
		}
	}
	t.Fatalf("never rate limited (last %d)", last)
}
