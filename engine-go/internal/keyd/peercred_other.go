//go:build !linux

package keyd

import "net"

// PeerUIDCheck has no peer credentials to read on this platform: the unix
// socket's file mode is the only gate (development hosts; production is Linux).
func PeerUIDCheck(uids ...uint32) func(net.Conn) error {
	return func(net.Conn) error { return nil }
}
