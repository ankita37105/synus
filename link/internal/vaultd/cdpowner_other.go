//go:build !linux

package vaultd

// No /proc: the vault cannot tell who owns the debugging port, so it refuses to apply a session.
func realCDPOwnerCheck(host string, port int, agentUID int, strict bool) (string, error) {
	return "", errf("cdp_not_agent_browser", "the debugging port's owner cannot be verified on this platform")
}
