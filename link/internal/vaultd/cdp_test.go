package vaultd

import "testing"

// The agent's Chromium uses a random debugging port: a 0 entry admits any unprivileged loopback port
// (the owner check in attach still decides), a fixed list keeps refusing other ports.
func TestParseCDPURLAnyPort(t *testing.T) {
	if _, err := parseCDPURL("http://127.0.0.1:41234", []int{9222, 0}); err != nil {
		t.Fatalf("random port with 0 entry refused: %v", err)
	}
	if _, err := parseCDPURL("http://127.0.0.1:41234", []int{9222}); err == nil {
		t.Fatal("random port accepted without a 0 entry")
	}
	if _, err := parseCDPURL("http://127.0.0.1:80", []int{0}); err == nil {
		t.Fatal("privileged port accepted")
	}
	if _, err := parseCDPURL("http://10.0.0.5:41234", []int{0}); err == nil {
		t.Fatal("non-loopback host accepted")
	}
}
