//go:build unix && !linux

package delegate

import "net"

// peerUID is unknown off Linux; the 0600/0660 socket and 0700/0750 directory protect it.
func peerUID(net.Conn) (int, error) { return -1, nil }
