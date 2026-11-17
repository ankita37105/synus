//go:build linux

package vaultd

import (
	"net"
	"os"
	"testing"
)

// On a real Linux /proc: a listener opened by this very process is owned by our uid, but its executable is the test
// binary, not a browser, so the check must refuse it; and a listener owned by someone else must be refused too.
func TestRealProcRefusesNonBrowserListener(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("needs a non-root uid")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback")
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if _, err := realCDPOwnerCheck("127.0.0.1", port, os.Getuid(), false); err == nil {
		t.Fatal("the test binary was accepted as the agent's Chrome")
	}
	if _, err := realCDPOwnerCheck("127.0.0.1", port, os.Getuid()+1, false); err == nil {
		t.Fatal("a listener of another uid was accepted")
	}
}
