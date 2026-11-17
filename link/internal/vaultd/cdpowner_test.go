package vaultd

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fakeProc struct {
	files map[string]string
	dirs  map[string][]string
	links map[string]string
}

func (p fakeProc) ReadFile(n string) ([]byte, error) {
	if s, ok := p.files[n]; ok {
		return []byte(s), nil
	}
	return nil, os.ErrNotExist
}

func (p fakeProc) ReadDir(n string) ([]string, error) {
	if d, ok := p.dirs[n]; ok {
		return d, nil
	}
	return nil, errors.New("permission denied")
}

func (p fakeProc) Readlink(n string) (string, error) {
	if l, ok := p.links[n]; ok {
		return l, nil
	}
	return "", errors.New("permission denied")
}

const tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

func tcpLine(local string, uid int, inode string) string {
	return "   0: " + local + " 00000000:0000 0A 00000000:00000000 00:00000000 00000000  " + itoa(uid) + "        0 " + inode + " 1 0000000000000000 100 0 0 10 0\n"
}

func TestParseProcNetTCP(t *testing.T) {
	data := tcpHeader + tcpLine("0100007F:2406", 1001, "555") + tcpLine("0100007F:1F90", 0, "556") +
		"   2: 0100007F:2406 0100007F:C000 01 00000000:00000000 00:00000000 00000000  1001        0 557 1 0\n" // ESTABLISHED, ignored
	ls := parseProcNetTCP([]byte(data), 9222, false)
	if len(ls) != 1 || ls[0].uid != 1001 || ls[0].inode != "555" || ls[0].addr.String() != "127.0.0.1" {
		t.Fatalf("%+v", ls)
	}
	v6 := tcpHeader + "   0: 00000000000000000000000001000000:2406 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1001        0 9 1 0\n"
	ls = parseProcNetTCP([]byte(v6), 9222, true)
	if len(ls) != 1 || ls[0].addr.String() != "::1" {
		t.Fatalf("%+v", ls)
	}
}

func chromeProc(uid int) fakeProc {
	return fakeProc{
		files: map[string]string{"/proc/net/tcp": tcpHeader + tcpLine("0100007F:2406", uid, "555")},
		dirs:  map[string][]string{"/proc": {"1", "4242", "self"}, "/proc/4242/fd": {"0", "7"}},
		links: map[string]string{"/proc/4242/fd/7": "socket:[555]", "/proc/4242/exe": "/opt/chrome/chrome"},
	}
}

func TestCheckCDPOwner(t *testing.T) {
	const agent = 1001
	// The agent's Chrome: verified down to the executable.
	if lvl, err := checkCDPOwner(chromeProc(agent), "127.0.0.1", 9222, agent, true); err != nil || lvl != "exe" {
		t.Fatalf("%q %v", lvl, err)
	}
	// Someone else's listener.
	if _, err := checkCDPOwner(chromeProc(1002), "127.0.0.1", 9222, agent, false); err == nil {
		t.Fatal("another account's listener accepted")
	}
	// Right account, but the holder is not a browser (a fake CDP server the agent started).
	p := chromeProc(agent)
	p.links["/proc/4242/exe"] = "/usr/bin/python3.12"
	if _, err := checkCDPOwner(p, "127.0.0.1", 9222, agent, false); err == nil {
		t.Fatal("a non-browser listener was accepted")
	}
	for _, exe := range []string{"/usr/bin/chromium", "/usr/bin/google-chrome-stable", "/x/chrome (deleted)"} {
		p.links["/proc/4242/exe"] = exe
		if lvl, err := checkCDPOwner(p, "127.0.0.1", 9222, agent, false); err != nil || lvl != "exe" {
			t.Fatalf("%s: %q %v", exe, lvl, err)
		}
	}
	// No listener at all.
	empty := fakeProc{files: map[string]string{"/proc/net/tcp": tcpHeader}}
	if _, err := checkCDPOwner(empty, "127.0.0.1", 9222, agent, false); err == nil {
		t.Fatal("no listener accepted")
	}
	// Processes of other accounts cannot be inspected: the kernel's socket uid decides, unless strict.
	blind := chromeProc(agent)
	blind.dirs = map[string][]string{"/proc": {"4242"}}
	if lvl, err := checkCDPOwner(blind, "127.0.0.1", 9222, agent, false); err != nil || lvl != "uid" {
		t.Fatalf("%q %v", lvl, err)
	}
	if _, err := checkCDPOwner(blind, "127.0.0.1", 9222, agent, true); err == nil {
		t.Fatal("strict mode accepted an uninspectable listener")
	}
	// A second listener on the same port that belongs to someone else (wildcard bind) is ambiguous: refused.
	two := chromeProc(agent)
	two.files["/proc/net/tcp"] += tcpLine("00000000:2406", 1002, "600")
	if _, err := checkCDPOwner(two, "127.0.0.1", 9222, agent, false); err == nil {
		t.Fatal("ambiguous listeners accepted")
	}
	// Non-loopback host, uid 0 agent, unreadable table.
	if _, err := checkCDPOwner(chromeProc(agent), "10.0.0.5", 9222, agent, false); err == nil {
		t.Fatal("non-loopback accepted")
	}
	if _, err := checkCDPOwner(chromeProc(0), "127.0.0.1", 9222, 0, false); err == nil {
		t.Fatal("uid 0 accepted")
	}
	if _, err := checkCDPOwner(fakeProc{}, "127.0.0.1", 9222, agent, false); err == nil {
		t.Fatal("unreadable /proc accepted")
	}
}

func TestExeIsBrowser(t *testing.T) {
	for _, p := range []string{"/opt/chrome-linux/chrome", "/usr/bin/chromium-browser", "/home/synus/.cache/ms-playwright/chromium-1/chrome-linux/chrome"} {
		if !exeIsBrowser(p) {
			t.Fatalf("%s", p)
		}
	}
	for _, p := range []string{"/usr/bin/python3", "/tmp/chrome-fake/server", "/bin/nc", ""} {
		if exeIsBrowser(p) {
			t.Fatalf("%s", p)
		}
	}
}

func TestBrowserChildHelpers(t *testing.T) {
	args := browserArgs("/var/lib/synus-vault-browser/p-1", false)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--remote-debugging-pipe") || strings.Contains(joined, "--remote-debugging-port") ||
		strings.Contains(joined, "--no-sandbox") || !strings.Contains(joined, "--user-data-dir=/var/lib/synus-vault-browser/p-1") {
		t.Fatalf("%s", joined)
	}
	if !strings.Contains(strings.Join(browserArgs("/p", true), " "), "--no-sandbox") {
		t.Fatal("no-sandbox knob ignored")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "chrome")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if got, err := findBrowserBinary(bin, nil); err != nil || got != bin {
			t.Fatalf("%q %v", got, err)
		}
		if _, err := findBrowserBinary(filepath.Join(dir, "nope"), []string{bin}); err == nil {
			t.Fatal("an explicit missing binary fell back to the search list")
		}
		if got, err := findBrowserBinary("", []string{filepath.Join(dir, "x"), bin}); err != nil || got != bin {
			t.Fatalf("%q %v", got, err)
		}
	}
	if _, err := findBrowserBinary("relative/chrome", nil); err == nil {
		t.Fatal("relative path accepted")
	}
}

func TestPipeTransportFraming(t *testing.T) {
	c1, c2 := net.Pipe()
	a, b := newPipeTransport(c1), newPipeTransport(c2)
	go func() {
		_ = a.send(t.Context(), []byte(`{"id":1}`))
		_ = a.send(t.Context(), []byte(strings.Repeat("x", 200<<10)))
	}()
	m, err := b.recv()
	if err != nil || string(m) != `{"id":1}` {
		t.Fatalf("%q %v", m, err)
	}
	m, err = b.recv()
	if err != nil || len(m) != 200<<10 {
		t.Fatalf("%d %v", len(m), err)
	}
	a.close()
	if _, err := b.recv(); err == nil {
		t.Fatal("no error after close")
	}
}
