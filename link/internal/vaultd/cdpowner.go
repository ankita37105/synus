package vaultd

import (
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

// Before the vault puts a session into "the agent's browser" it checks that the debugging port really is the
// agent's Chrome: the agent controls what listens on 127.0.0.1:9222 (it can kill Chrome and bind a fake server),
// and another account could do the same. The kernel's table of listening sockets (/proc/net/tcp, world readable)
// names the account that owns the socket; when vaultd may also read /proc/<pid>/fd and /exe (CAP_SYS_PTRACE) the
// executable must additionally be a Chrome.

// procFS is the part of /proc this check reads (a fake in tests).
type procFS interface {
	ReadFile(name string) ([]byte, error)
	ReadDir(name string) ([]string, error)
	Readlink(name string) (string, error)
}

type tcpListener struct {
	uid   int
	inode string
	addr  net.IP
}

// parseProcNetTCP returns the LISTEN sockets on port from the text of /proc/net/tcp (v6=false) or tcp6.
func parseProcNetTCP(data []byte, port int, v6 bool) []tcpListener {
	var out []tcpListener
	lines := strings.Split(string(data), "\n")
	for i, ln := range lines {
		if i == 0 {
			continue // header
		}
		f := strings.Fields(ln)
		if len(f) < 10 || f[3] != "0A" { // 0A = TCP_LISTEN
			continue
		}
		la := strings.SplitN(f[1], ":", 2)
		if len(la) != 2 {
			continue
		}
		p, err := strconv.ParseUint(la[1], 16, 32)
		if err != nil || int(p) != port {
			continue
		}
		ip, ok := parseProcAddr(la[0], v6)
		if !ok {
			continue
		}
		uid, err := strconv.Atoi(f[7])
		if err != nil {
			continue
		}
		out = append(out, tcpListener{uid: uid, inode: f[9], addr: ip})
	}
	return out
}

// parseProcAddr decodes the kernel's host-byte-order hex words.
func parseProcAddr(h string, v6 bool) (net.IP, bool) {
	n := 8
	if v6 {
		n = 32
	}
	if len(h) != n {
		return nil, false
	}
	b := make([]byte, n/2)
	for w := 0; w < n/8; w++ { // each 32-bit word is printed in host (little-endian) order
		for k := 0; k < 4; k++ {
			v, err := strconv.ParseUint(h[w*8+k*2:w*8+k*2+2], 16, 8)
			if err != nil {
				return nil, false
			}
			b[w*4+3-k] = byte(v)
		}
	}
	return net.IP(b), true
}

// reaches reports whether a listener on l can accept a connection to host (a loopback literal).
func (l tcpListener) reaches(host net.IP) bool {
	if l.addr.IsUnspecified() {
		return true
	}
	return l.addr.Equal(host)
}

var browserExeNames = map[string]bool{
	"chrome": true, "chromium": true, "chromium-browser": true, "google-chrome": true,
	"google-chrome-stable": true, "chrome-headless-shell": true, "headless_shell": true,
}

func exeIsBrowser(p string) bool {
	p = strings.TrimSuffix(p, " (deleted)")
	return browserExeNames[filepath.Base(p)]
}

// checkCDPOwner returns "exe" (listener is the agent's Chrome process) or "uid" (the listening socket belongs to the
// agent account; the process could not be inspected). Anything else is an error.
func checkCDPOwner(fs procFS, host string, port int, agentUID int, strict bool) (string, error) {
	refuse := errf("cdp_not_agent_browser", "the debugging port is not served by the agent's browser; nothing was applied")
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || !ip.IsLoopback() || agentUID <= 0 {
		return "", refuse
	}
	var ls []tcpListener
	for _, t := range []struct {
		f  string
		v6 bool
	}{{"/proc/net/tcp", false}, {"/proc/net/tcp6", true}} {
		b, err := fs.ReadFile(t.f)
		if err != nil {
			if !t.v6 {
				return "", errf("cdp_not_agent_browser", "could not verify who listens on the debugging port; nothing was applied")
			}
			continue
		}
		for _, l := range parseProcNetTCP(b, port, t.v6) {
			if l.reaches(ip) {
				ls = append(ls, l)
			}
		}
	}
	if len(ls) == 0 {
		return "", refuse
	}
	for _, l := range ls {
		if l.uid != agentUID {
			return "", refuse
		}
	}
	// Executable check: find the process holding the socket.
	want := map[string]bool{}
	for _, l := range ls {
		want["socket:["+l.inode+"]"] = true
	}
	pids, _ := fs.ReadDir("/proc")
	found := false
	for _, pid := range pids {
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		fds, err := fs.ReadDir("/proc/" + pid + "/fd")
		if err != nil {
			continue
		}
		for _, fd := range fds {
			t, err := fs.Readlink("/proc/" + pid + "/fd/" + fd)
			if err != nil || !want[t] {
				continue
			}
			exe, err := fs.Readlink("/proc/" + pid + "/exe")
			if err != nil {
				return "", refuse
			}
			if !exeIsBrowser(exe) {
				return "", refuse
			}
			found = true
		}
	}
	if found {
		return "exe", nil
	}
	if strict {
		return "", errf("cdp_not_agent_browser", "could not inspect the debugging port's process; nothing was applied")
	}
	return "uid", nil
}
