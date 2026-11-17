//go:build !linux

package vaultd

// agentWritable has no ownership model off Linux. vaultd only runs for real on Linux (dropToAgent refuses
// elsewhere), so this exists only so dev builds and tests compile; it must never be relied on for safety.
func agentWritable(string, int) bool { return false }
